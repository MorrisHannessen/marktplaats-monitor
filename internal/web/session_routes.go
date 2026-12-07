package web

import (
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// The account's signed-in Marktplaats session (#74): its state and
// disconnecting it. Admins only. No answer ever holds the session itself, and
// none of this is in MCP. Connecting waits for the user's pick of how the
// session gets in (#74, Q1).

// sessionAnswer is what GET /api/account/marktplaats-session answers.
type sessionAnswer struct {
	// Live is MARKTPLAATS_SESSION_LIVE: off, the app uses no session.
	Live      bool               `json:"live"`
	Connected bool               `json:"connected"`
	Session   *store.SessionView `json:"session"`
}

func registerSessionRoutes(rt *routes, a *authGate) {
	rt.admin("GET /api/account/marktplaats-session", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		view, ok, err := a.store.SessionView(r.Context(), admin.ID)
		if err != nil {
			slog.Error("marktplaats session", "error", err)
			apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
			return
		}
		out := sessionAnswer{Live: a.store.SessionLive, Connected: ok}
		if ok {
			out.Session = &view
		}
		writeJSON(w, out)
	})
	rt.admin("DELETE /api/account/marktplaats-session", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		deleted, err := a.store.DisconnectSession(r.Context(), admin.ID, time.Now())
		if err != nil {
			slog.Error("marktplaats session: disconnect", "error", err)
			apiError(w, r, http.StatusInternalServerError, i18n.E("web.something_wrong"))
			return
		}
		if deleted {
			slog.Info("marktplaats session disconnected", "user_id", admin.ID)
		}
		writeJSON(w, sessionAnswer{Live: a.store.SessionLive})
	})
}
