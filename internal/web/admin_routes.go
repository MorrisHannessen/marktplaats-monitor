package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// The admin page for accounts: the list, and what an admin may do to another
// account (store.AdminAction). Only admins reach these routes. None of them
// changes a role: make-admin and remove-admin on the server do.

// adminError answers an error from the admin page.
func adminError(w http.ResponseWriter, r *http.Request, err error) {
	var status int
	switch {
	case errors.Is(err, store.ErrAdminNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrSessionEnded):
		// A reset or "sign out everywhere" ended the admin's session while
		// this request ran.
		status = http.StatusUnauthorized
	case errors.Is(err, store.ErrNotAdmin), errors.Is(err, store.ErrAdminSelf), errors.Is(err, store.ErrAdminTargetAdmin):
		status = http.StatusForbidden
	case errors.Is(err, store.ErrAdminTargetDeleted), errors.Is(err, store.ErrAdminTargetBlocked), errors.Is(err, store.ErrAdminResetRecent):
		status = http.StatusConflict
	case errors.Is(err, store.ErrMailOff):
		status = http.StatusServiceUnavailable
	case errors.Is(err, store.ErrMailBudget):
		mailBudgetFull(w, r)
		return
	default:
		slog.Error("admin page", "error", err)
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return
	}
	apiError(w, r, status, err)
}

func registerAdminRoutes(rt *routes, a *authGate) {
	// The admin page for the scrapers: which ones run, work or stand by, and
	// what they search for. It shows every account's search texts, so it is
	// for admins alone. POST /api/resume starts stopped scrapers again.
	rt.admin("GET /api/admin/scrapers", func(w http.ResponseWriter, r *http.Request) {
		view, err := a.store.AdminScrapers(r.Context(), time.Now())
		if err != nil {
			adminError(w, r, err)
			return
		}
		lang := i18n.FromRequest(r)
		for i := range view.Scrapers {
			view.Scrapers[i].Reason = store.NoteText(lang, view.Scrapers[i].Reason)
		}
		writeJSON(w, view)
	})
	rt.admin("GET /api/admin/accounts", func(w http.ResponseWriter, r *http.Request) {
		admin, _ := accountFrom(r)
		overview, err := a.store.AdminAccounts(r.Context(), admin.ID, time.Now())
		if err != nil {
			adminError(w, r, err)
			return
		}
		writeJSON(w, overview)
	})
	for _, action := range store.AdminActions {
		rt.admin("POST /api/admin/accounts/{id}/"+string(action), func(w http.ResponseWriter, r *http.Request) {
			admin, _ := accountFrom(r)
			target := r.PathValue("id")
			var in struct {
				Password string `json:"password"`
			}
			if action == store.AdminDelete {
				if !readBody(w, r, &in) {
					return
				}
			} else if !emptyBody(w, r) {
				return
			}
			if !monitor.UUIDPattern.MatchString(target) {
				apiError(w, r, http.StatusNotFound, store.ErrAdminNotFound)
				return
			}
			// A reset link reaches the account only by email. The delete
			// still works while email is off; it just emails nobody.
			if action == store.AdminReset && (!a.mailOK(w, r) || !a.mailBudgetOK(w, r, store.MailAccount)) {
				return
			}
			if action == store.AdminReset && a.front.site == "" {
				// A link without the site's address doesn't work. serve warns about it.
				slog.Error("admin page: APP_URL is not set, so no reset link can be made")
				apiError(w, r, http.StatusServiceUnavailable, i18n.E("admin.reset_unavailable"))
				return
			}
			if action == store.AdminDelete {
				// The refusals first: they don't cost a password attempt. Then
				// the admin's own password, checked the way sign-in checks one.
				if err := a.store.CheckAdminAction(r.Context(), admin.ID, target, action); err != nil {
					adminError(w, r, err)
					return
				}
				if !a.passwordOK(w, r, admin.ID, in.Password) {
					return
				}
			}
			if err := a.store.AdminAction(r.Context(), admin.ID, sessionHash(r), target, action, a.front.site, time.Now()); err != nil {
				adminError(w, r, err)
				return
			}
			// IDs only: never an address or a password.
			slog.Info("admin action", "admin_id", admin.ID, "user_id", target, "action", string(action))
			account, err := a.store.AdminAccount(r.Context(), admin.ID, target, time.Now())
			if err != nil {
				adminError(w, r, err)
				return
			}
			writeJSON(w, map[string]store.AdminAccount{"account": account})
		})
	}
}
