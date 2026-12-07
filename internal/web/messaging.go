package web

import (
	"net/http"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// UUIDPattern matches a UUID as Postgres prints it.
var UUIDPattern = monitor.UUIDPattern

func registerMessagingRoutes(rt *routes, s *store.Store, fleet *monitor.Fleet) {
	registerAccountRoutes(rt, s)
	rt.admin("GET /api/messages", func(w http.ResponseWriter, r *http.Request) {
		watch := r.URL.Query().Get("watch_id")
		if watch != "" {
			if _, err := fleet.Lookup(watch); err != nil {
				settingsError(w, r, err)
				return
			}
		}
		before := r.URL.Query().Get("before")
		if before != "" && !UUIDPattern.MatchString(before) {
			apiError(w, r, 400, i18n.E("web.message_cursor_invalid"))
			return
		}
		items, err := s.SellerMessages(r.Context(), watch, before)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		paused, err := s.Queries.MessagingPaused(r.Context())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		lang := i18n.FromRequest(r)
		for i := range items {
			items[i].Reason = store.NoteText(lang, items[i].Reason)
		}
		writeJSON(w, map[string]any{"items": items, "paused": paused, "automatic_available": false, "reason": config.ErrMessagingUnavailable.Text(i18n.FromRequest(r))})
	})
	rt.admin("POST /api/messages/pause", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Paused bool `json:"paused"`
		}
		if !readBody(w, r, &in) {
			return
		}
		if err := s.Queries.SetMessagingPaused(r.Context(), in.Paused); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, map[string]bool{"paused": in.Paused})
	})
	rt.admin("POST /api/messages/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		id := r.PathValue("id")
		if !UUIDPattern.MatchString(id) {
			apiError(w, r, 400, i18n.E("web.message_id_invalid"))
			return
		}
		n, err := s.Queries.CancelDraft(r.Context(), db.CancelDraftParams{ID: id, Now: time.Now()})
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if n != 1 {
			apiError(w, r, 409, i18n.E("web.draft_gone"))
			return
		}
		writeJSON(w, map[string]string{"status": "cancelled"})
	})
}
