package web

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// The account page (#17). The routes that change the account need its
// session; the links from the emails work without one, because their token
// proves the inbox. A wrong password answers 403, not 401: the app takes any
// 401 outside sign-in as an ended session.

// sessionHash is the hash of this request's session token.
func sessionHash(r *http.Request) []byte {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	return hashToken(cookie.Value)
}

// passwordOK checks the account's password the way sign-in does: the attempt
// counts before the check, so five wrong ones lock the IP out for a minute,
// and a wrong one is answered after a second. A right one takes back only
// its own attempt. A stolen session can't guess
// the password quickly. ok is false when the request is answered.
func (a *authGate) passwordOK(w http.ResponseWriter, r *http.Request, user, password string) bool {
	ip := a.front.clientIP(r)
	locked, err := a.attempt(r, ip, time.Now())
	if err != nil {
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return false
	}
	if locked {
		w.Header().Set("Retry-After", "60")
		apiError(w, r, 429, i18n.E("web.signin_limit"))
		return false
	}
	release, slot := hashSlot(w, r)
	if !slot {
		// No hash ran: the attempt counted above doesn't count.
		a.refund(r, ip)
		return false
	}
	ok, err := a.store.CheckPassword(r.Context(), user, password)
	release()
	if err != nil {
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return false
	}
	if !ok {
		time.Sleep(time.Second)
		apiError(w, r, http.StatusForbidden, store.ErrWrongPassword)
		return false
	}
	a.refund(r, ip)
	return true
}

// accountError answers an error from an account action.
func accountError(w http.ResponseWriter, r *http.Request, err error) {
	var status int
	switch {
	case errors.Is(err, store.ErrEmailChangeLimit):
		w.Header().Set("Retry-After", "3600")
		status = http.StatusTooManyRequests
	case errors.Is(err, store.ErrNoPendingEmail):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrEmailTaken):
		status = http.StatusConflict
	case errors.Is(err, store.ErrAdminOnServer), errors.Is(err, store.ErrReauthNeeded):
		// Reauth: the page asks "ben jij het?" and tries again (#107).
		status = http.StatusForbidden
	case errors.Is(err, store.ErrReauthCodeGone):
		status = http.StatusGone
	case errors.Is(err, store.ErrSessionEnded):
		// A reset, a delete or "sign out everywhere" elsewhere ended it while
		// this request ran.
		status = http.StatusUnauthorized
	case errors.Is(err, store.ErrSameEmail), errors.Is(err, store.ErrPasswordRule):
		status = http.StatusBadRequest
	case errors.Is(err, store.ErrMailOff):
		status = http.StatusServiceUnavailable
	case errors.Is(err, store.ErrMailBudget):
		mailBudgetFull(w, r)
		return
	default:
		if e, ok := errors.AsType[*i18n.Error](err); ok && e.Key == "account.email_invalid" {
			status = http.StatusBadRequest
			break
		}
		slog.Error("account", "error", err)
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return
	}
	apiError(w, r, status, err)
}

// siteOK refuses an action whose email needs a link while APP_URL is unset:
// a link without the site's address doesn't work. serve warns about it.
func (a *authGate) siteOK(w http.ResponseWriter, r *http.Request) bool {
	if a.front.site != "" {
		return true
	}
	slog.Error("email change: APP_URL is not set, so no link can be made")
	apiError(w, r, http.StatusServiceUnavailable, i18n.E("account.email_change_unavailable"))
	return false
}

func registerAccountPageRoutes(rt *routes, a *authGate) {
	rt.user("GET /api/account", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		details, err := a.store.AccountDetails(r.Context(), account.ID, sessionHash(r), time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		writeJSON(w, details)
	})
	// Every session ends; this browser gets a new one in the same transaction,
	// so a copy of its old cookie stops working too.
	rt.user("POST /api/account/password", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Current  string `json:"current"`
			Password string `json:"password"`
		}
		if !readBody(w, r, &in) || !a.passwordOK(w, r, account.ID, in.Current) {
			return
		}
		if store.PasswordRule(in.Password) != nil || in.Password == in.Current {
			apiError(w, r, http.StatusBadRequest, store.ErrPasswordRule)
			return
		}
		release, slot := hashSlot(w, r)
		if !slot {
			return
		}
		password, err := store.HashNewPassword(in.Password)
		release()
		token, next, nextErr := newSession()
		if err == nil {
			err = nextErr
		}
		if err == nil {
			err = a.store.ChangePassword(r.Context(), account.ID, sessionHash(r), password, next, a.front.site, time.Now())
		}
		if err != nil {
			accountError(w, r, err)
			return
		}
		slog.Info("password changed", "user_id", account.ID)
		a.useSession(w, r, token)
		writeJSON(w, map[string]int{"other_sessions": 0})
	})
	// The first password of an account made with a code (#33): no current one
	// to type, since nobody knows it. The session must have proved it's the
	// owner in the last minutes (#107): a sign-in or an emailed code. The other
	// sessions and the agent keys stay.
	rt.user("POST /api/account/password/first", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Password string `json:"password"`
		}
		if !readBody(w, r, &in) {
			return
		}
		if store.PasswordRule(in.Password) != nil {
			apiError(w, r, http.StatusBadRequest, store.ErrPasswordRule)
			return
		}
		// A hash is 600,000 rounds: an account that has a password is refused
		// before it, and the others count as a sign-in attempt of the IP, so a
		// burst of requests can't keep the CPU busy (#103).
		user, err := a.store.Queries.UserByID(r.Context(), account.ID)
		if err != nil {
			accountError(w, r, err)
			return
		}
		if user.PasswordSet {
			apiError(w, r, http.StatusConflict, store.ErrPasswordSet)
			return
		}
		ip, now := a.front.clientIP(r), time.Now()
		// Before the hash; SetFirstPassword checks again, holding the account.
		if !a.reauthFresh(w, r, account.ID, now) {
			return
		}
		locked, err := a.attempt(r, ip, now)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if locked {
			w.Header().Set("Retry-After", "60")
			apiError(w, r, 429, i18n.E("web.signin_limit"))
			return
		}
		release, slot := hashSlot(w, r)
		if !slot {
			// No hash ran: the attempt counted above doesn't count.
			a.refund(r, ip)
			return
		}
		password, err := store.HashNewPassword(in.Password)
		release()
		if err == nil {
			// The window as it is now, after the wait for a hash slot.
			err = a.store.SetFirstPassword(r.Context(), account.ID, sessionHash(r), password, a.front.site, time.Now())
		}
		if errors.Is(err, store.ErrPasswordSet) {
			apiError(w, r, http.StatusConflict, err)
			return
		}
		if err != nil {
			accountError(w, r, err)
			return
		}
		a.refund(r, ip)
		slog.Info("first password set", "user_id", account.ID)
		writeJSON(w, map[string]bool{"password_set": true})
	})
	// No password: ending sessions only protects the account.
	rt.user("POST /api/account/sessions/end-others", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		token, next, err := newSession()
		if err == nil {
			err = a.store.EndSessions(r.Context(), account.ID, sessionHash(r), next, time.Now())
		}
		if err != nil {
			accountError(w, r, err)
			return
		}
		a.useSession(w, r, token)
		writeJSON(w, map[string]int{"other_sessions": 0})
	})
	// Always 202 for a valid new address, also when another account has it: a
	// signed-in user can't use this to find out who has an account. While
	// email is off it and the resend answer 503 mail.off, before the password
	// counts; cancelling an address that waits still works.
	rt.user("POST /api/account/email", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) || !a.siteOK(w, r) || !a.mailBudgetOK(w, r, store.MailAccount) || !a.passwordOK(w, r, account.ID, in.Password) {
			return
		}
		pending, err := a.store.RequestEmailChange(r.Context(), account.ID, sessionHash(r), in.Email, a.front.site, time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"pending_email": pending})
	})
	rt.user("POST /api/account/email/resend", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !a.mailOK(w, r) || !emptyBody(w, r) || !a.siteOK(w, r) || !a.mailBudgetOK(w, r, store.MailAccount) {
			return
		}
		pending, err := a.store.ResendEmailChange(r.Context(), account.ID, sessionHash(r), a.front.site, time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"pending_email": pending})
	})
	rt.user("POST /api/account/email/cancel", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		if err := a.store.CancelEmailChange(r.Context(), account.ID, sessionHash(r), time.Now()); err != nil {
			accountError(w, r, err)
			return
		}
		writeJSON(w, map[string]any{"pending_email": nil})
	})
	rt.user("POST /api/account/delete", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Password string `json:"password"`
		}
		if !readBody(w, r, &in) {
			return
		}
		// Before the password: an admin can't delete here whatever they type.
		if account.Admin() {
			apiError(w, r, http.StatusForbidden, store.ErrAdminOnServer)
			return
		}
		if !a.passwordOK(w, r, account.ID, in.Password) {
			return
		}
		email, err := a.store.DeleteAccount(r.Context(), account.ID, sessionHash(r), a.front.site, time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		slog.Info("account deleted", "user_id", account.ID)
		a.setCookie(w, r, "", -1)
		r.Header.Del("Cookie")
		writeJSON(w, map[string]string{"email": email})
	})
	// The links from the emails. Opening a page only checks its link; the
	// button uses it, so mail scanners that open every link can't.
	for _, undo := range []bool{false, true} {
		base := "/api/email-change"
		if undo {
			base += "/undo"
		}
		rt.open("POST "+base+"/check", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Token string `json:"token"`
			}
			if !readBody(w, r, &in) || a.lockedOut(w, r) {
				return
			}
			link, err := a.store.CheckEmailLink(r.Context(), in.Token, undo, time.Now())
			if err != nil {
				a.resetError(w, r, err)
				return
			}
			writeJSON(w, link)
		})
	}
	rt.open("POST /api/email-change/confirm", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if !readBody(w, r, &in) || a.lockedOut(w, r) {
			return
		}
		email, err := a.store.ConfirmEmailChange(r.Context(), in.Token, a.front.site, time.Now())
		switch {
		case errors.Is(err, store.ErrEmailLinkInvalid):
			a.resetError(w, r, err)
		case err != nil:
			accountError(w, r, err)
		default:
			slog.Info("email address changed")
			writeJSON(w, map[string]string{"email": email})
		}
	})
	// Every session ends, so this browser's cookie goes too. A normal account
	// gets a reset link's token, so the page can open "Kies een nieuw
	// wachtwoord" at once.
	rt.open("POST /api/email-change/undo", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if !readBody(w, r, &in) || a.lockedOut(w, r) {
			return
		}
		email, reset, err := a.store.UndoEmailChange(r.Context(), in.Token, time.Now())
		switch {
		case errors.Is(err, store.ErrUndoLinkInvalid):
			a.resetError(w, r, err)
			return
		case err != nil:
			accountError(w, r, err)
			return
		}
		slog.Info("email address changed back")
		a.setCookie(w, r, "", -1)
		r.Header.Del("Cookie")
		out := map[string]string{"email": email}
		if reset != "" {
			out["reset_token"] = reset
		}
		writeJSON(w, out)
	})
}
