package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

func registerWatchRoutes(rt *routes, fleet *monitor.Fleet) {
	// Light limits per account (#111): deal lists the cache doesn't hold, and
	// price histories.
	histories := newWindow()
	rt.user("GET /api/watches/{id}/deals", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		filter := r.URL.Query().Get("view")
		if filter == "" {
			filter = "saved"
		}
		offset := 0
		if raw := r.URL.Query().Get("offset"); raw != "" {
			offset, err = strconv.Atoi(raw)
			if err != nil || offset < 0 || offset > store.DealEvaluationLimit {
				apiError(w, r, 400, i18n.E("web.deal_offset_invalid"))
				return
			}
		}
		if !config.Contains([]string{"saved", "all", "review", "overview"}, filter) {
			apiError(w, r, 400, i18n.E("web.deal_view_invalid"))
			return
		}
		limit := 30
		if filter == "overview" {
			limit = 3
		}
		settings, err := m.View()
		if err != nil {
			settingsError(w, r, err)
			return
		}
		view, err := m.Store.Deals(rt.assessGate(r.Context(), account.ID), settings.Config, time.Now(), filter, offset, limit, i18n.FromRequest(r))
		if errors.Is(err, store.ErrTooManyReads) {
			w.Header().Set("Retry-After", "60")
			apiError(w, r, http.StatusTooManyRequests, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, view)
	})
	rt.user("GET /api/watches/{id}/history", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		days := deals.HistoryDays[0]
		if raw := r.URL.Query().Get("days"); raw != "" {
			days, err = strconv.Atoi(raw)
			if err != nil || !slices.Contains(deals.HistoryDays, days) {
				apiError(w, r, 400, i18n.E("web.history_days_invalid"))
				return
			}
		}
		settings, err := m.View()
		if err != nil {
			settingsError(w, r, err)
			return
		}
		if wait, ok := histories.allow(account.ID, historiesPerMinute); !ok {
			tooMany(w, r, wait)
			return
		}
		history, err := m.Store.PriceHistory(r.Context(), settings.Config, time.Now(), days)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, history)
	})
	rt.user("GET /api/week", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		view, err := fleet.DashboardFor(account)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		week, err := weekOf(r, fleet, account, view.Watches, time.Now())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, week)
	})
	rt.user("GET /api/watches", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		view, err := fleet.DashboardFor(account)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, dashboardIn(i18n.FromRequest(r), view))
	})
	rt.user("POST /api/watches", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var input struct {
			Config json.RawMessage `json:"config"`
			// The product this one replaces (#15).
			Replace *monitor.Replace `json:"replace"`
		}
		if !readBody(w, r, &input) {
			return
		}
		cfg, err := config.DecodeProduct(input.Config)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		view, err := fleet.CreateFor(cfg, account, input.Replace)
		if err != nil {
			watchError(w, r, fleet, account, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		writeJSON(w, view)
	})
	rt.user("GET /api/watches/{id}", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		view, err := m.View()
		if err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.user("PUT /api/watches/{id}", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		var input struct {
			Config   json.RawMessage `json:"config"`
			Revision int64           `json:"revision"`
		}
		if !readBody(w, r, &input) {
			return
		}
		cfg, err := config.DecodeProduct(input.Config)
		if err == nil {
			err = monitor.AccountRules(cfg, account)
		}
		if err != nil {
			settingsError(w, r, err)
			return
		}
		view, err := m.Update(cfg, input.Revision)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.user("GET /api/watches/{id}/status", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		st, err := m.Status()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, runtimeIn(i18n.FromRequest(r), st))
	})
	rt.user("POST /api/watches/{id}/monitor", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		var input struct {
			Action   string `json:"action"`
			Revision int64  `json:"revision"`
		}
		if !readBody(w, r, &input) {
			return
		}
		if input.Action != "start" && input.Action != "pause" {
			settingsError(w, r, i18n.E("web.action_invalid"))
			return
		}
		current, err := m.View()
		if err != nil {
			settingsError(w, r, err)
			return
		}
		cfg := current.Config
		cfg.Monitor.Enabled = input.Action == "start"
		view, err := m.Update(cfg, input.Revision)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, view)
	})
	rt.user("POST /api/watches/{id}/check", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		m, err := fleet.Owned(r.PathValue("id"), account.ID)
		if err != nil {
			settingsError(w, r, err)
			return
		}
		if !emptyBody(w, r) {
			return
		}
		if err = m.RequestCheck(); err != nil {
			apiError(w, r, 409, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		writeJSON(w, map[string]string{"status": "queued"})
	})
	rt.user("POST /api/watches/{id}/archive", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var input struct {
			Revision int64 `json:"revision"`
		}
		if !readBody(w, r, &input) {
			return
		}
		if fleet.OwnerOf(r.PathValue("id")) != account.ID {
			settingsError(w, r, monitor.ErrWatchNotFound)
			return
		}
		if err := fleet.Archive(r.PathValue("id"), input.Revision); err != nil {
			settingsError(w, r, err)
			return
		}
		writeJSON(w, map[string]any{"status": "archived", "revision": input.Revision + 1})
	})
	rt.user("POST /api/watches/{id}/restore", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var input struct {
			Revision int64 `json:"revision"`
			// The product this one replaces: undoing a swap (#15).
			Replace *monitor.Replace `json:"replace"`
		}
		if !readBody(w, r, &input) {
			return
		}
		view, err := fleet.Restore(r.PathValue("id"), input.Revision, account, input.Replace)
		if err != nil {
			watchError(w, r, fleet, account, err)
			return
		}
		writeJSON(w, view)
	})
}

// watchError answers an error of a create, track or restore. A normal account
// at its limit gets 409 with the product it follows, so the app can offer to
// replace it (#15).
func watchError(w http.ResponseWriter, r *http.Request, fleet *monitor.Fleet, account store.Account, err error) {
	if !errors.Is(err, monitor.ErrWatchLimit) {
		settingsError(w, r, err)
		return
	}
	lang := i18n.FromRequest(r)
	body := map[string]any{"error": monitor.ErrWatchLimit.Text(lang), "code": monitor.ErrWatchLimit.Key, "limit": monitor.WatchLimit(account)}
	if watches, err := fleet.Primary.Store.UserWatches(r.Context(), account.ID); err == nil && len(watches) > 0 {
		current := watches[0]
		body["current"] = map[string]any{"id": current.ID, "query": current.Config.Search.Query, "revision": current.Revision}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusConflict)
	writeJSON(w, body)
}

// weekEvent is a change of one of the account's products, for the week line.
type weekEvent struct {
	deals.HistoryEvent
	WatchID string `json:"watch_id"`
	Query   string `json:"query"`
}

// weekView is the dashboard's "Deze week" line (GET /api/week): what changed
// across the account's products in the last deals.WeekDays calendar days, as
// counts and as the newest maxWeekEvents changes of each kind, so every count
// opens a list. Gone listings don't count.
type weekView struct {
	Days       int         `json:"days"`
	Found      int         `json:"found"`
	PriceDrops int         `json:"price_drops"`
	ScamHidden int         `json:"scam_hidden"`
	Events     []weekEvent `json:"events"`
}

const maxWeekEvents = 60

func weekOf(r *http.Request, fleet *monitor.Fleet, account store.Account, watches []monitor.WatchView, now time.Time) (weekView, error) {
	out := weekView{Days: deals.WeekDays, Events: []weekEvent{}}
	for _, watch := range watches {
		m, err := fleet.Owned(watch.ID, account.ID)
		if err != nil {
			continue // archived or deleted since the list was read
		}
		events, err := m.Store.RecentEvents(r.Context(), watch.Config, now, deals.WeekDays)
		if err != nil {
			return out, err
		}
		for _, e := range events {
			switch e.Kind {
			case "found":
				out.Found++
			case "price_drop":
				out.PriceDrops++
			case "scam_hidden":
				out.ScamHidden++
			default:
				continue
			}
			out.Events = append(out.Events, weekEvent{e, watch.ID, watch.Config.Search.Query})
		}
	}
	slices.SortStableFunc(out.Events, func(a, b weekEvent) int { return cmp.Compare(b.AtMS, a.AtMS) })
	kept, per := out.Events[:0], map[string]int{}
	for _, e := range out.Events {
		if per[e.Kind] < maxWeekEvents {
			per[e.Kind]++
			kept = append(kept, e)
		}
	}
	out.Events = kept
	return out, nil
}
