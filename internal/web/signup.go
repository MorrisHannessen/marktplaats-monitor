package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Sign-up with a confirmed address (#18). Account maken makes a pending
// sign-up and emails a code and a link; the account is made only when one of
// them comes back. While email is off (MAIL_ENABLED=false) Account maken makes
// the account at once, and the code and link routes answer 503 mail.off. All
// routes are open, and keep the cross-origin, CSRF and JSON checks every POST
// has.

// signupCookie ties the tab that signed up to its pending sign-up. It only
// goes to the sign-up routes, and lasts as long as a code.
const signupCookie = "mp_signup"

// signupAnswerTime is how long Account maken takes, whatever happened, so the
// time doesn't tell whether the address has an account. Tests shorten it.
var signupAnswerTime = time.Second

// maxPrompt is the longest product the landing page passes on.
const maxPrompt = 300

func (a *authGate) setSignupCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: signupCookie, Value: value, Path: "/api/signup", HttpOnly: true, Secure: a.front.https(r), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

// signupTicket is the request's mp_signup cookie, or "".
func signupTicket(r *http.Request) string {
	cookie, err := r.Cookie(signupCookie)
	if err != nil || len(cookie.Value) != 64 {
		return ""
	}
	return cookie.Value
}

// apiErrorWith is apiError with more fields in the body, such as how many
// tries are left.
func apiErrorWith(w http.ResponseWriter, r *http.Request, status int, err *i18n.Error, extra map[string]any) {
	text, code := i18n.Message(i18n.FromRequest(r), err)
	body := map[string]any{"error": text, "code": code}
	for k, v := range extra {
		body[k] = v
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// failedTry counts a wrong code, link or password as a failed sign-in, so
// guessing locks the IP out like wrong passwords do. It reports whether the
// answer was a lockout.
func (a *authGate) failedTry(w http.ResponseWriter, r *http.Request) bool {
	locked, err := a.attempt(r, a.front.clientIP(r), time.Now())
	if err == nil && locked {
		w.Header().Set("Retry-After", "60")
		apiError(w, r, 429, i18n.E("web.signin_limit"))
		return true
	}
	return false
}

// signupError answers an error from the code, resend or link routes.
func (a *authGate) signupError(w http.ResponseWriter, r *http.Request, err error) {
	var wrong store.ErrSignupCodeWrong
	var wait store.ErrSignupResendWait
	switch {
	case errors.As(err, &wrong):
		if !a.failedTry(w, r) {
			apiErrorWith(w, r, 400, wrong.I18n(), map[string]any{"tries_left": wrong.TriesLeft})
		}
	case errors.Is(err, store.ErrSignupUsedUp):
		// The last wrong code: it counts like the others.
		if !a.failedTry(w, r) {
			apiError(w, r, http.StatusGone, err)
		}
	case errors.Is(err, store.ErrSignupLinkInvalid):
		if !a.failedTry(w, r) {
			apiError(w, r, http.StatusGone, err)
		}
	case errors.Is(err, store.ErrSignupWrongPassword):
		if !a.failedTry(w, r) {
			apiError(w, r, http.StatusForbidden, err)
		}
	case errors.As(err, &wait):
		w.Header().Set("Retry-After", strconv.Itoa(wait.Seconds))
		apiErrorWith(w, r, 429, wait.I18n(), map[string]any{"retry_after": wait.Seconds})
	case errors.Is(err, store.ErrCodeDayLimit):
		w.Header().Set("Retry-After", "86400")
		apiError(w, r, 429, err)
	case errors.Is(err, store.ErrCodePending):
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrCodeLocked):
		w.Header().Set("Retry-After", "86400")
		apiError(w, r, http.StatusTooManyRequests, store.ErrSignupCodeLocked)
	case errors.Is(err, store.ErrSignupEmailLimit):
		w.Header().Set("Retry-After", "3600")
		apiError(w, r, 429, err)
	case errors.Is(err, store.ErrSignupExpired), errors.Is(err, store.ErrSignupDone), errors.Is(err, store.ErrSignupGone):
		apiError(w, r, http.StatusGone, err)
	case errors.Is(err, store.ErrAccountExists):
		// Only after the code or link proved the inbox, or while email is off.
		apiError(w, r, http.StatusConflict, err)
	case errors.Is(err, store.ErrMailOff):
		apiError(w, r, http.StatusServiceUnavailable, err)
	case errors.Is(err, store.ErrMailBudget):
		mailBudgetFull(w, r)
	default:
		slog.Error("sign-up", "error", err)
		apiError(w, r, 500, i18n.E("web.something_wrong"))
	}
}

// signedUp starts the new account's session in this browser and answers with
// it, the product and the MCP answer, so the app carries on as before.
func (a *authGate) signedUp(w http.ResponseWriter, r *http.Request, token string, done store.Confirmed) {
	if a.store.MailOff {
		slog.Info("account made without a code: email is off", "user_id", done.User)
	} else {
		slog.Info("account confirmed", "user_id", done.User)
	}
	a.setSignupCookie(w, r, "", -1)
	a.useSession(w, r, token)
	a.knownNetwork(r, done.Email)
	view := a.view(r)
	view["prompt"] = done.Prompt
	view["mcp"] = done.MCP
	writeJSON(w, view)
}

func registerSignupRoutes(rt *routes, a *authGate) {
	// Always 202, in the same time and with the same cookie, for a free and a
	// taken address: only the free one gets the code. While email is off, the
	// account at once: 200 and signed in, or 409 for a taken address.
	rt.open("POST /api/signup", func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var in struct {
			Email    string `json:"email"`
			Password string `json:"password"`
			Prompt   string `json:"prompt"`
			MCP      bool   `json:"mcp"`
		}
		if !readBody(w, r, &in) {
			return
		}
		in.Email = strings.TrimSpace(in.Email)
		if !store.ValidEmail(in.Email) {
			apiError(w, r, 400, i18n.E("account.email_invalid"))
			return
		}
		if err := store.PasswordRule(in.Password); err != nil {
			apiError(w, r, 400, err)
			return
		}
		allowed, err := a.signupAllowed(r, a.front.clientIP(r), start)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", "3600")
			apiError(w, r, 429, i18n.E("web.signup_limit"))
			return
		}
		release, slot := hashSlot(w, r)
		if !slot {
			return
		}
		password, err := store.HashNewPassword(in.Password)
		release()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		prompt := strings.TrimSpace(in.Prompt)
		for utf8.RuneCountInString(prompt) > maxPrompt {
			_, size := utf8.DecodeLastRuneInString(prompt)
			prompt = prompt[:len(prompt)-size]
		}
		signup := store.SignupStart{Email: in.Email, Password: password, Lang: i18n.FromRequest(r), Prompt: prompt, MCP: in.MCP, Network: networkKey(a.front.clientIP(r))}
		// A code or "you already have an account": the public group, asked
		// before the address is looked up.
		if !a.store.MailOff && !a.mailBudgetOK(w, r, store.MailPublic) {
			return
		}
		if a.store.MailOff {
			// No code can reach the inbox: the account is made and signed in
			// now, and answered like a confirmed one. A taken address is told
			// so (409), as a code for it would be: this is why the wait below
			// isn't needed.
			token, next, err := newSession()
			if err != nil {
				apiError(w, r, 500, i18n.E("web.something_wrong"))
				return
			}
			done, err := a.store.SignupWithoutEmail(r.Context(), signup, next, time.Now())
			if err != nil {
				a.signupError(w, r, err)
				return
			}
			a.signedUp(w, r, token, done)
			return
		}
		if a.front.site == "" {
			// The email then has the code only. serve warns about it at startup.
			slog.Warn("sign-up: APP_URL is not set, so the email has no link")
		}
		ticket, err := a.store.StartSignup(r.Context(), signup, a.front.site, start)
		time.Sleep(time.Until(start.Add(signupAnswerTime)))
		if err != nil {
			a.signupError(w, r, err)
			return
		}
		a.setSignupCookie(w, r, ticket, int(store.SignupLifetime/time.Second))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]string{"email": in.Email})
	})
	// The code, typed in the tab that signed up. This and the routes below
	// answer 503 mail.off while email is off: no code or link was sent.
	rt.open("POST /api/signup/verify", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Code string `json:"code"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) {
			return
		}
		if a.lockedOut(w, r) {
			return
		}
		ticket := signupTicket(r)
		if ticket == "" {
			apiError(w, r, http.StatusGone, store.ErrSignupGone)
			return
		}
		token, next, err := newSession()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		code := strings.ReplaceAll(in.Code, " ", "")
		done, err := a.store.VerifySignupCode(r.Context(), ticket, code, networkKey(a.front.clientIP(r)), next, time.Now())
		if err != nil {
			a.signupError(w, r, err)
			return
		}
		a.signedUp(w, r, token, done)
	})
	// Stuur opnieuw: a new code and link; the old ones stop working.
	rt.open("POST /api/signup/resend", func(w http.ResponseWriter, r *http.Request) {
		if !a.mailOK(w, r) || !emptyBody(w, r) {
			return
		}
		ticket := signupTicket(r)
		if ticket == "" {
			apiError(w, r, http.StatusGone, store.ErrSignupGone)
			return
		}
		if !a.mailBudgetOK(w, r, store.MailPublic) {
			return
		}
		if err := a.store.ResendSignup(r.Context(), ticket, a.front.site, networkKey(a.front.clientIP(r)), time.Now()); err != nil {
			a.signupError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]int{"retry_after": int(store.SignupResendGap / time.Second)})
	})
	// Says whom a link is for and whether this is the browser that signed up,
	// without using it: opening the page uses nothing.
	rt.open("POST /api/signup/link/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) {
			return
		}
		if a.lockedOut(w, r) {
			return
		}
		email, same, err := a.store.CheckSignupLink(r.Context(), in.Token, signupTicket(r), time.Now())
		if err != nil {
			a.signupError(w, r, err)
			return
		}
		writeJSON(w, map[string]any{"email": email, "same_browser": same})
	})
	// Uses a link: in another browser with the password chosen at sign-up.
	rt.open("POST /api/signup/link/confirm", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if !a.mailOK(w, r) || !readBody(w, r, &in) {
			return
		}
		// Checking the password is a hash: it counts as a sign-in attempt
		// before it runs, so requests sent at once can't each cost one (#119).
		ip := a.front.clientIP(r)
		if locked, err := a.attempt(r, ip, time.Now()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		} else if locked {
			w.Header().Set("Retry-After", "60")
			apiError(w, r, 429, i18n.E("web.signin_limit"))
			return
		}
		token, next, err := newSession()
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		release, slot := hashSlot(w, r)
		if !slot {
			// No hash ran: the attempt counted above doesn't count.
			a.refund(r, ip)
			return
		}
		done, err := a.store.ConfirmSignupLink(r.Context(), in.Token, signupTicket(r), in.Password, next, time.Now())
		release()
		switch {
		// Counted already, above.
		case errors.Is(err, store.ErrSignupLinkInvalid):
			apiError(w, r, http.StatusGone, err)
			return
		case errors.Is(err, store.ErrSignupWrongPassword):
			apiError(w, r, http.StatusForbidden, err)
			return
		case err != nil:
			a.signupError(w, r, err)
			return
		}
		a.refund(r, ip)
		a.signedUp(w, r, token, done)
	})
}
