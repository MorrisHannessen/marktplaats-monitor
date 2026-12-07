package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Where an account's alerts go (#33): Telegram (telegram_routes.go) and email
// (store/alert_email.go). Profiel and set_alerts on /mcp use these.
func registerAlertRoutes(rt *routes, st *store.Store) {
	rt.user("GET /api/account/alerts", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		settings, err := st.AlertSettingsOf(r.Context(), account.ID)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, alertSettingsView(st, settings))
	})
	rt.user("POST /api/account/alerts", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Email bool `json:"email"`
		}
		if !readBody(w, r, &in) {
			return
		}
		settings, err := st.SetAlertEmail(r.Context(), account.ID, in.Email, time.Now())
		if errors.Is(err, store.ErrMailOff) {
			apiError(w, r, http.StatusServiceUnavailable, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		slog.Info("email alerts", "user_id", account.ID, "on", in.Email)
		writeJSON(w, alertSettingsView(st, settings))
	})
}

// alertSettingsView is the answer of both routes. mail is false while email
// is off: then email alerts can't be turned on.
func alertSettingsView(st *store.Store, s store.AlertSettings) map[string]bool {
	return map[string]bool{"email": s.Email, "telegram": s.Telegram, "mail": !st.MailOff}
}
