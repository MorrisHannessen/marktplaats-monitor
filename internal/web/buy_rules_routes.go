package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// The Koopregels (#76): what the AI buyer may do on its own, per product and
// per account. Admins only, for their own products, until #83 adds a switch
// per account. Nothing here enforces them (#78, #83).

// buyRulesError answers an error of the Koopregels.
func buyRulesError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *i18n.Error
	switch {
	case errors.Is(err, store.ErrBuyRulesConflict):
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrBuyRulesProduct):
		apiError(w, r, http.StatusNotFound, err)
	case errors.Is(err, store.ErrBuyNotAdmin):
		apiError(w, r, http.StatusForbidden, err)
	case errors.As(err, &invalid):
		apiError(w, r, http.StatusBadRequest, err)
	default:
		slog.Error("buy rules", "error", err)
		apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
	}
}

func registerBuyRulesRoutes(rt *routes, a *authGate) {
	// product returns the product ID of the request; a bad ID is a product
	// that doesn't exist.
	product := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		id := r.PathValue("id")
		if !monitor.UUIDPattern.MatchString(id) {
			buyRulesError(w, r, store.ErrBuyRulesProduct)
			return "", false
		}
		return id, true
	}
	rt.admin("GET /api/watches/{id}/buy-rules", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		id, ok := product(w, r)
		if !ok {
			return
		}
		view, err := a.store.BuyRules(r.Context(), id, admin.ID)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.admin("PUT /api/watches/{id}/buy-rules", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		id, ok := product(w, r)
		if !ok {
			return
		}
		var in struct {
			Rules    json.RawMessage `json:"rules"`
			Revision int64           `json:"revision"`
		}
		if !readBody(w, r, &in) {
			return
		}
		rules, err := config.DecodeBuyRules(in.Rules)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		view, err := a.store.SaveBuyRules(r.Context(), id, admin.ID, rules, in.Revision)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		slog.Info("buy rules saved", "watch_id", id, "mode", rules.Mode)
		writeJSON(w, view)
	})
	rt.admin("GET /api/account/buyer", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		view, err := a.store.BuyerAccount(r.Context(), admin.ID)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.admin("PUT /api/account/buyer", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		var in struct {
			Settings json.RawMessage `json:"settings"`
			Revision int64           `json:"revision"`
		}
		if !readBody(w, r, &in) {
			return
		}
		settings, err := config.DecodeBuyerAccount(in.Settings)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		view, err := a.store.SaveBuyerAccount(r.Context(), admin.ID, settings, in.Revision)
		if err != nil {
			buyRulesError(w, r, err)
			return
		}
		slog.Info("buyer account saved", "user_id", admin.ID)
		writeJSON(w, view)
	})
}
