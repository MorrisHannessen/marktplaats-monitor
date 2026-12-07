package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// The Dealregels page (admins only): the rules that turn listings into deals
// for every product. GET shows them, POST …/try tries changed rules on what
// the products already saw, and PUT saves them. Nothing here searches
// Marktplaats or sends an alert.

// dealRulesError answers an error of the Dealregels page.
func dealRulesError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *i18n.Error
	switch {
	case errors.Is(err, store.ErrDealRulesConflict):
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrDealRulesProduct):
		apiError(w, r, http.StatusNotFound, err)
	case errors.As(err, &invalid):
		apiError(w, r, http.StatusBadRequest, err)
	default:
		slog.Error("deal rules", "error", err)
		apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
	}
}

// dealRulesFrom reads rules sent by the page; what they leave out is the default.
func dealRulesFrom(w http.ResponseWriter, r *http.Request, raw json.RawMessage) (config.DealRules, bool) {
	rules, err := config.DecodeDealRules(raw)
	if err != nil {
		apiError(w, r, http.StatusBadRequest, err)
		return rules, false
	}
	return rules, true
}

func registerDealRulesRoutes(rt *routes, a *authGate) {
	rt.admin("GET /api/admin/deal-rules", func(w http.ResponseWriter, r *http.Request) {
		view, err := a.store.DealRulesPage(r.Context(), time.Now())
		if err != nil {
			dealRulesError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.admin("POST /api/admin/deal-rules/try", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Product string          `json:"product"`
			Rules   json.RawMessage `json:"rules"`
		}
		if !readBody(w, r, &in) {
			return
		}
		if in.Product != "" && !monitor.UUIDPattern.MatchString(in.Product) {
			apiError(w, r, http.StatusNotFound, store.ErrDealRulesProduct)
			return
		}
		rules, ok := dealRulesFrom(w, r, in.Rules)
		if !ok {
			return
		}
		trial, err := a.store.TryDealRules(r.Context(), in.Product, rules, time.Now())
		if err != nil {
			dealRulesError(w, r, err)
			return
		}
		writeJSON(w, trial)
	})
	rt.admin("PUT /api/admin/deal-rules", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		var in struct {
			Version string          `json:"version"`
			Rules   json.RawMessage `json:"rules"`
		}
		if !readBody(w, r, &in) {
			return
		}
		rules, ok := dealRulesFrom(w, r, in.Rules)
		if !ok {
			return
		}
		if err := a.store.SaveDealRules(r.Context(), admin.ID, rules, in.Version); err != nil {
			dealRulesError(w, r, err)
			return
		}
		slog.Info("deal rules saved", "admin_id", admin.ID)
		view, err := a.store.DealRulesPage(r.Context(), time.Now())
		if err != nil {
			dealRulesError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
}
