package web

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Proving it's you again (#107, store/reauth.go): before an AI key, an app's
// Toestaan or a first password, the page asks "Eerst even: ben jij het?" and
// sends the password or an emailed code here.

// reauthFresh answers 403 account.reauth_needed unless this session proved
// it's the owner in the last minutes. ok is false when the request is
// answered.
func (a *authGate) reauthFresh(w http.ResponseWriter, r *http.Request, user string, now time.Time) bool {
	state, err := a.store.ReauthState(r.Context(), user, sessionHash(r), now)
	if err != nil {
		accountError(w, r, err)
		return false
	}
	if state.FreshUntil == nil {
		apiError(w, r, http.StatusForbidden, store.ErrReauthNeeded)
		return false
	}
	return true
}

func registerReauthRoutes(rt *routes, a *authGate) {
	// Whether this session can go ahead, and how the account proves it.
	rt.user("GET /api/account/reauth", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		state, err := a.store.ReauthState(r.Context(), account.ID, sessionHash(r), time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		writeJSON(w, state)
	})
	// The password, counted like a sign-in, or the emailed code.
	rt.user("POST /api/account/reauth", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if !readBody(w, r, &in) {
			return
		}
		var err error
		switch {
		case in.Password != "":
			if !a.passwordOK(w, r, account.ID, in.Password) {
				return
			}
			err = a.store.Reauthenticated(r.Context(), account.ID, sessionHash(r), time.Now())
		case in.Code != "":
			// A locked-out IP gets no code checked, like /agent/confirm.
			if a.lockedOut(w, r) {
				return
			}
			err = a.store.ReauthWithCode(r.Context(), account.ID, sessionHash(r), in.Code, time.Now())
		default:
			apiError(w, r, http.StatusBadRequest, i18n.E("account.reauth_choose"))
			return
		}
		if err != nil {
			a.reauthError(w, r, err)
			return
		}
		state, err := a.store.ReauthState(r.Context(), account.ID, sessionHash(r), time.Now())
		if err != nil {
			accountError(w, r, err)
			return
		}
		writeJSON(w, state)
	})
	rt.user("POST /api/account/reauth/code", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		if !emptyBody(w, r) {
			return
		}
		if err := a.store.SendReauthCode(r.Context(), account.ID, sessionHash(r), time.Now()); err != nil {
			a.reauthError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

// reauthError answers an error from the re-auth routes. A wrong code counts
// as a failed sign-in of the IP too.
func (a *authGate) reauthError(w http.ResponseWriter, r *http.Request, err error) {
	var wrong store.ErrSignupCodeWrong
	var wait store.ErrSignupResendWait
	switch {
	case errors.As(err, &wrong):
		if !a.failedTry(w, r) {
			apiErrorWith(w, r, 400, wrong.I18n(), map[string]any{"tries_left": wrong.TriesLeft})
		}
	case errors.Is(err, store.ErrSignupUsedUp):
		if !a.failedTry(w, r) {
			apiError(w, r, http.StatusGone, err)
		}
	case errors.As(err, &wait):
		w.Header().Set("Retry-After", strconv.Itoa(wait.Seconds))
		apiErrorWith(w, r, 429, wait.I18n(), map[string]any{"retry_after": wait.Seconds})
	case errors.Is(err, store.ErrSignupEmailLimit):
		w.Header().Set("Retry-After", "3600")
		apiError(w, r, 429, err)
	default:
		accountError(w, r, err)
	}
}
