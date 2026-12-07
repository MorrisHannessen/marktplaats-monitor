package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Password reset (#16). All three routes are open, and keep the cross-origin,
// CSRF and JSON checks every POST has.
// resetsPerHour is how many reset requests one client IP may send in an hour.
const resetsPerHour = 10

// resetAnswerTime is how long a reset request takes, whatever happened, so the
// time doesn't tell whether an account exists. Sending happens later, from the
// outbox. Tests shorten it.
var resetAnswerTime = time.Second

// resetAllowed limits each client to resetsPerHour requests an hour, and its
// IPv6 /48 to wideFactor times as many.
func (a *authGate) resetAllowed(r *http.Request, now time.Time) (bool, error) {
	allowed := true
	for _, c := range limitKeys(a.front.clientIP(r), resetsPerHour) {
		n, err := a.store.Queries.CountResetRequest(r.Context(), db.CountResetRequestParams{Ip: c.key, Now: &now, WindowStart: timePtr(now.Add(-time.Hour))})
		if err != nil {
			return false, err
		}
		allowed = allowed && n <= int32(c.max)
	}
	return allowed, nil
}

// lockedOut answers 429 when the client is locked out of signing in, without
// counting an attempt. ok is false when the request is answered.
func (a *authGate) lockedOut(w http.ResponseWriter, r *http.Request) bool {
	locked, err := a.locked(r, a.front.clientIP(r), time.Now())
	if err != nil {
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return true
	}
	if locked {
		w.Header().Set("Retry-After", "60")
		apiError(w, r, 429, i18n.E("web.signin_limit"))
	}
	return locked
}

// resetError answers an error from checking or using a link. A link that
// doesn't work counts as a failed sign-in, so wrong tokens lock the IP out like
// wrong passwords do. A link that works counts as nothing, and never clears
// the count either: that is a correct password's job alone.
func (a *authGate) resetError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrResetLinkInvalid) || errors.Is(err, store.ErrEmailLinkInvalid) || errors.Is(err, store.ErrUndoLinkInvalid) {
		locked, countErr := a.attempt(r, a.front.clientIP(r), time.Now())
		if countErr == nil && locked {
			w.Header().Set("Retry-After", "60")
			apiError(w, r, 429, i18n.E("web.signin_limit"))
			return
		}
		apiError(w, r, http.StatusGone, err)
		return
	}
	slog.Error("password reset", "error", err)
	apiError(w, r, 500, i18n.E("web.something_wrong"))
}

func registerPasswordResetRoutes(rt *routes, a *authGate) {
	// Always 202, in the same time, for an unknown email, an admin and a normal
	// account: only the last gets an email, at most ResetEmailsPerHour an hour.
	// While email is off, 503 mail.off for everyone. The links that exist
	// keep working (check and confirm below): they need no email.
	rt.open("POST /api/password-reset", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var in struct {
			Email string `json:"email"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) {
			return
		}
		in.Email = strings.TrimSpace(in.Email)
		if !store.ValidEmail(in.Email) {
			apiError(w, r, 400, i18n.E("account.email_invalid"))
			return
		}
		allowed, err := a.resetAllowed(r, start)
		if err != nil {
			slog.Error("password reset request", "error", err)
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, i18n.E("web.reset_limit"))
			return
		}
		// Before the address is looked up, so an unknown one is answered the
		// same. The form is open to anyone: its links are public (#106).
		if !a.mailBudgetOK(w, r, store.MailPublic) {
			return
		}
		if a.front.site == "" {
			// Without the site's address there is no link to send. serve warns
			// about it at startup.
			slog.Error("password reset: APP_URL is not set, so no link can be made")
		} else {
			user, outcome, err := a.store.RequestReset(r.Context(), in.Email, a.front.site, start)
			switch {
			case errors.Is(err, store.ErrMailBudget):
				// The budget filled after the question. Every address takes a
				// slot, so this says nothing about who has an account.
				time.Sleep(time.Until(start.Add(resetAnswerTime)))
				mailBudgetFull(w, r)
				return
			case err != nil:
				// The same answer anyway: only a real account writes rows, so a
				// failure there mustn't tell who has one. The log says what failed.
				slog.Error("password reset request", "user_id", user, "error", err)
			case outcome != store.ResetUnknown:
				// The account and the outcome; never the email address.
				slog.Info("password reset requested", "user_id", user, "outcome", outcome)
			}
		}
		time.Sleep(time.Until(start.Add(resetAnswerTime)))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"status": "sent"})
	})
	// Says whom a link is for, without using it: opening the page uses nothing.
	rt.open("POST /api/password-reset/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if !readBody(w, r, &in) {
			return
		}
		if a.lockedOut(w, r) {
			return
		}
		email, err := a.store.CheckReset(r.Context(), in.Token, time.Now())
		if err != nil {
			a.resetError(w, r, err)
			return
		}
		writeJSON(w, map[string]string{"email": email})
	})
	// Uses a link: the new password, and every session of the account ends.
	rt.open("POST /api/password-reset/confirm", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if !readBody(w, r, &in) {
			return
		}
		// Before anything else: a password that breaks the rule leaves the link
		// as it is, to try again, and doesn't count as an attempt.
		if err := store.PasswordRule(in.Password); err != nil {
			apiError(w, r, 400, err)
			return
		}
		if a.lockedOut(w, r) {
			return
		}
		// A quick look first: hashing takes a moment, and a wrong link
		// shouldn't cost it. ConfirmReset checks the link again, holding it.
		if _, err := a.store.CheckReset(r.Context(), in.Token, time.Now()); err != nil {
			a.resetError(w, r, err)
			return
		}
		// The hash counts as a sign-in attempt, before it runs: requests sent
		// at once with one link can't each cost a hash (#119).
		ip := a.front.clientIP(r)
		if locked, err := a.attempt(r, ip, time.Now()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		} else if locked {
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
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		user, email, err := a.store.ConfirmReset(r.Context(), in.Token, password, a.front.site, time.Now())
		if errors.Is(err, store.ErrResetLinkInvalid) {
			// Used or replaced since the look above: counted once already.
			apiError(w, r, http.StatusGone, err)
			return
		}
		if err != nil {
			a.resetError(w, r, err)
			return
		}
		a.refund(r, ip)
		slog.Info("password reset", "user_id", user)
		// This browser's session, if it had one, ended with the others.
		a.setCookie(w, r, "", -1)
		r.Header.Del("Cookie")
		writeJSON(w, map[string]string{"email": email})
	})
}
