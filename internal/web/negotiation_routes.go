package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// The AI buyer's negotiations (#77): the list, one with everything that
// happened, answering its question, and pause, resume, take over, hand back
// and cancel. Admins only for now, each on their own negotiations, while the
// buyer is on for the account (#83). Nothing here sends to Marktplaats.

// negotiationError answers an error of these routes.
func negotiationError(w http.ResponseWriter, r *http.Request, err error) {
	var known *i18n.Error
	switch {
	case errors.Is(err, store.ErrNegotiationNotFound), errors.Is(err, store.ErrApprovalNotFound):
		apiError(w, r, http.StatusNotFound, err)
	case errors.Is(err, store.ErrNegotiationNotAllowed), errors.Is(err, store.ErrNoPickup), errors.Is(err, store.ErrPickupTime), errors.Is(err, store.ErrNegotiationNotYours), errors.Is(err, store.ErrNegotiationPaused),
		errors.Is(err, store.ErrBuyerStopped):
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrBuyerOff):
		apiError(w, r, http.StatusForbidden, err)
	case errors.As(err, &known):
		apiError(w, r, http.StatusBadRequest, err)
	default:
		slog.Error("negotiations", "error", err)
		apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
	}
}

// writeNegotiation answers a change to a negotiation: err, or the
// negotiation as it is now.
func writeNegotiation(w http.ResponseWriter, r *http.Request, st *store.Store, account, id string, err error) {
	if err != nil {
		negotiationError(w, r, err)
		return
	}
	detail, err := st.NegotiationDetail(r.Context(), account, id, time.Now())
	if err != nil {
		negotiationError(w, r, err)
		return
	}
	writeJSON(w, detail.Negotiation)
}

func registerNegotiationRoutes(rt *routes, st *store.Store) {
	rt.admin("GET /api/negotiations", func(w http.ResponseWriter, r *http.Request) {
		account, _ := accountFrom(r)
		view := store.NegotiationView(r.URL.Query().Get("view"))
		if view == "" {
			view = store.ViewOpen
		}
		if !view.Valid() {
			apiError(w, r, http.StatusBadRequest, store.ErrNegotiationView)
			return
		}
		list, err := st.Negotiations(r.Context(), account.ID, view, r.URL.Query().Get("before"), time.Now())
		if err != nil {
			negotiationError(w, r, err)
			return
		}
		writeJSON(w, list)
	})
	rt.admin("GET /api/negotiations/{id}", func(w http.ResponseWriter, r *http.Request) {
		account, _ := accountFrom(r)
		detail, err := st.NegotiationDetail(r.Context(), account.ID, r.PathValue("id"), time.Now())
		if err != nil {
			negotiationError(w, r, err)
			return
		}
		writeJSON(w, detail)
	})
	controls := map[string]func(ctx context.Context, account, id string, now time.Time) error{
		"pause":     st.PauseNegotiation,
		"resume":    st.ResumeNegotiation,
		"take-over": st.TakeOverNegotiation,
		"hand-back": st.HandBackNegotiation,
		"cancel":    st.CancelNegotiation,
	}
	// The pickup (#81): can't make it, picked up, didn't work out. The body
	// names the pickup the user saw ({at_ms}): a pickup moved since is
	// another one.
	pickups := map[string]func(ctx context.Context, account, id string, via store.PickupVia, now time.Time) error{
		"cant":   st.CantMakePickup,
		"done":   st.PickupDone,
		"failed": st.PickupFailed,
	}
	for name, control := range pickups {
		rt.admin("POST /api/negotiations/{id}/pickup/"+name, func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				AtMS  int64  `json:"at_ms"`
				Place string `json:"place"`
			}
			if !readBody(w, r, &in) {
				return
			}
			if in.AtMS <= 0 {
				apiError(w, r, http.StatusBadRequest, store.ErrPickupAt)
				return
			}
			account, _ := accountFrom(r)
			id := r.PathValue("id")
			if err := control(r.Context(), account.ID, id, store.PickupVia{AtMS: in.AtMS, Place: in.Place, Timed: true}, time.Now()); err != nil {
				negotiationError(w, r, err)
				return
			}
			detail, err := st.NegotiationDetail(r.Context(), account.ID, id, time.Now())
			if err != nil {
				negotiationError(w, r, err)
				return
			}
			writeJSON(w, detail.Negotiation)
		})
	}
	for name, control := range controls {
		rt.admin("POST /api/negotiations/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
			if !emptyBody(w, r) {
				return
			}
			account, _ := accountFrom(r)
			id := r.PathValue("id")
			writeNegotiation(w, r, st, account.ID, id, control(r.Context(), account.ID, id, time.Now()))
		})
	}
	// The user's own message or bid, in a negotiation they took over (#80).
	for name, kind := range map[string]buyer.SendKind{"messages": buyer.SendMessage, "bids": buyer.SendBid} {
		rt.admin("POST /api/negotiations/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Text        string `json:"text"`
				AmountCents int64  `json:"amount_cents"`
				Key         string `json:"key"`
			}
			if !readBody(w, r, &in) {
				return
			}
			account, _ := accountFrom(r)
			id := r.PathValue("id")
			err := st.SendAsUser(r.Context(), account.ID, id, store.UserSend{Kind: kind, Text: in.Text, AmountCents: in.AmountCents, Key: in.Key}, time.Now())
			writeNegotiation(w, r, st, account.ID, id, err)
		})
	}
	// How a negotiation the user took over went on (#80).
	rt.admin("POST /api/negotiations/{id}/state", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			State       string `json:"state"`
			AgreedCents int64  `json:"agreed_cents"`
		}
		if !readBody(w, r, &in) {
			return
		}
		account, _ := accountFrom(r)
		id := r.PathValue("id")
		err := st.SetStateAsUser(r.Context(), account.ID, id, buyer.State(in.State), in.AgreedCents, time.Now())
		writeNegotiation(w, r, st, account.ID, id, err)
	})
	// Pauzeer on a question (#80): pauses its negotiation only while that
	// question still asks, as the button in Telegram; a press on an old card
	// says what happened to it instead.
	rt.admin("POST /api/approvals/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		account, _ := accountFrom(r)
		err := st.PauseForApproval(r.Context(), 0, 0, account.ID, r.PathValue("id"), time.Now())
		switch {
		case errors.Is(err, store.ErrApprovalAnswered), errors.Is(err, store.ErrApprovalCancelled), errors.Is(err, store.ErrApprovalSuperseded):
			apiError(w, r, http.StatusConflict, err)
		case errors.Is(err, store.ErrApprovalExpired):
			apiError(w, r, http.StatusGone, err)
		case err != nil:
			negotiationError(w, r, err)
		default:
			writeJSON(w, map[string]bool{"paused": true})
		}
	})
	rt.admin("POST /api/approvals/{id}/answer", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Answer string `json:"answer"`
			Text   string `json:"text"`
		}
		if !readBody(w, r, &in) {
			return
		}
		account, _ := accountFrom(r)
		result, err := st.AnswerApproval(r.Context(), store.AnswerInput{ApprovalID: r.PathValue("id"), Account: account.ID,
			Answer: buyer.Answer(in.Answer), Text: in.Text, Via: buyer.Dashboard}, time.Now())
		switch {
		case errors.Is(err, store.ErrApprovalAnswered):
			apiErrorWith(w, r, http.StatusConflict, store.ErrApprovalAnswered, map[string]any{"approval": result.Approval})
		case errors.Is(err, store.ErrApprovalExpired):
			apiErrorWith(w, r, http.StatusGone, store.ErrApprovalExpired, map[string]any{"approval": result.Approval})
		case errors.Is(err, store.ErrApprovalCancelled):
			apiErrorWith(w, r, http.StatusConflict, store.ErrApprovalCancelled, map[string]any{"approval": result.Approval})
		case errors.Is(err, store.ErrApprovalNoLongerHolds):
			apiErrorWith(w, r, http.StatusConflict, store.ErrApprovalNoLongerHolds, map[string]any{"approval": result.Approval})
		case errors.Is(err, store.ErrApprovalSuperseded):
			apiErrorWith(w, r, http.StatusConflict, store.ErrApprovalSuperseded, map[string]any{"approval": result.Approval, "newer": result.Newer})
		case err != nil:
			negotiationError(w, r, err)
		default:
			writeJSON(w, result.Approval)
		}
	})
}
