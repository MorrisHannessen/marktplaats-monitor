package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// The AI buyer's switches (#83): where it stands and what the caps leave, the
// account's stop and resume, a product's pause, and an admin's switch per
// account and stop for everyone. Stopping works for any account and from a
// key (MCP); resuming, pausing a product back on and the admin's switches
// only from a browser session: a leaked key can stop the buyer, never let it
// go on.

// buyerLimitError answers an error of these routes.
func buyerLimitError(w http.ResponseWriter, r *http.Request, err error) {
	var known *i18n.Error
	switch {
	case errors.Is(err, store.ErrNegotiationProduct), errors.Is(err, store.ErrNegotiationNotFound):
		apiError(w, r, http.StatusNotFound, err)
	case errors.Is(err, store.ErrBuyerOff):
		apiError(w, r, http.StatusForbidden, err)
	case errors.As(err, &known):
		apiError(w, r, http.StatusBadRequest, err)
	default:
		slog.Error("buyer switches", "error", err)
		apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
	}
}

// browserOnly refuses a request made with a key: what lets the buyer go on.
func browserOnly(w http.ResponseWriter, r *http.Request) bool {
	if byAgent(r) {
		apiError(w, r, http.StatusForbidden, i18n.E("buyer.browser_only"))
		return false
	}
	return true
}

func registerBuyerLimitRoutes(rt *routes, st *store.Store) {
	status := func(w http.ResponseWriter, r *http.Request, account string) {
		out, err := st.BuyerStatus(r.Context(), account, time.Now())
		if err != nil {
			buyerLimitError(w, r, err)
			return
		}
		writeJSON(w, out)
	}
	rt.admin("GET /api/buyer", func(w http.ResponseWriter, r *http.Request) {
		account, _ := accountFrom(r)
		status(w, r, account.ID)
	})
	rt.user("POST /api/buyer/stop", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		via := store.ViaDashboard
		if byAgent(r) {
			via = store.ViaMCP
		}
		paused, err := st.StopBuyer(r.Context(), account.ID, via, 0, time.Now())
		if err != nil {
			buyerLimitError(w, r, err)
			return
		}
		writeJSON(w, map[string]int{"paused": paused})
	})
	rt.admin("POST /api/buyer/resume", func(w http.ResponseWriter, r *http.Request) {
		if !browserOnly(w, r) || !emptyBody(w, r) {
			return
		}
		account, _ := accountFrom(r)
		resumed, err := st.ResumeBuyer(r.Context(), account.ID, store.ViaDashboard, 0, 0, time.Now())
		if err != nil {
			buyerLimitError(w, r, err)
			return
		}
		writeJSON(w, map[string]int{"resumed": resumed})
	})
	for name, pause := range map[string]bool{"pause": true, "resume": false} {
		rt.admin("POST /api/watches/{id}/buyer/"+name, func(w http.ResponseWriter, r *http.Request) {
			if !pause && !browserOnly(w, r) || !emptyBody(w, r) {
				return
			}
			account, _ := accountFrom(r)
			if err := st.PauseProductBuyer(r.Context(), account.ID, r.PathValue("id"), pause, time.Now()); err != nil {
				buyerLimitError(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	rt.admin("GET /api/admin/accounts/{id}/buyer", func(w http.ResponseWriter, r *http.Request) {
		status(w, r, r.PathValue("id"))
	})
	rt.admin("PUT /api/admin/accounts/{id}/buyer", func(w http.ResponseWriter, r *http.Request) {
		if !browserOnly(w, r) {
			return
		}
		var in struct {
			On *bool `json:"on"`
		}
		if !readBody(w, r, &in) {
			return
		}
		if in.On == nil {
			apiError(w, r, http.StatusBadRequest, i18n.E("buyer.switch_invalid"))
			return
		}
		admin, _ := accountFrom(r)
		target := r.PathValue("id")
		if err := st.SetBuyerEnabled(r.Context(), admin.ID, target, *in.On, time.Now()); err != nil {
			buyerLimitError(w, r, err)
			return
		}
		status(w, r, target)
	})
	for name, stop := range map[string]bool{"stop": true, "resume": false} {
		rt.admin("POST /api/admin/buyer/"+name, func(w http.ResponseWriter, r *http.Request) {
			if !browserOnly(w, r) || !emptyBody(w, r) {
				return
			}
			admin, _ := accountFrom(r)
			if err := st.StopBuyerForAll(r.Context(), admin.ID, stop, time.Now()); err != nil {
				buyerLimitError(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
}
