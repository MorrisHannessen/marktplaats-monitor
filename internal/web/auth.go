package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// Sign-in for the accounts made with /api/signup (signup.go). Sessions are random tokens
// stored hashed in Postgres, so they survive restarts, work on every web copy
// and never leave the browser except in the HttpOnly cookie. The sign-in and
// sign-up limits per client IP are in Postgres too.
const (
	sessionCookie   = "mp_session"
	sessionLifetime = 365 * 24 * time.Hour
	loginLockout    = time.Minute
	loginAttempts   = 5
	// Wrong passwords stop counting after this long without an attempt. A
	// right one doesn't clear them, so signing in to your own account
	// between guesses doesn't get around the lockout (#102).
	loginForget = 15 * time.Minute
)

type authGate struct {
	store *store.Store
	front front
	// restore brings back a deleted account whose owner signed in and chose to
	// (#17), and returns how many products came back and how many the limits
	// kept archived. It is the fleet's, which knows the limits.
	restore func(ctx context.Context, user string, now time.Time) (back, held int, err error)
	// aiModel is the model of the AI check, for the homepage's example.
	aiModel *aiModel
}

// signupsPerHour is how many sign-ups one client IP may start in an hour.
const signupsPerHour = 5

func newAuthGate(s *store.Store, f front) *authGate {
	return &authGate{store: s, front: f}
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// session returns the signed-in account for the request's cookie.
func (a *authGate) session(r *http.Request) (store.Account, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || len(cookie.Value) != 64 {
		return store.Account{}, false
	}
	session, err := a.store.Queries.GetSession(r.Context(), hashToken(cookie.Value))
	if err != nil || !session.ExpiresAt.After(time.Now()) {
		return store.Account{}, false
	}
	return store.Account{ID: session.ID, Email: session.Email, Role: session.Role, Language: i18n.Lang(session.Language)}, true
}

// setCookie sets the session cookie, and the CSRF token that goes with it.
func (a *authGate) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/", HttpOnly: true, Secure: a.front.https(r), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
	w.Header().Set("X-CSRF-Token", csrfFor(value))
}

// view is the session as GET /api/session answers it. mail is false while
// email is switched off (MAIL_ENABLED=false), so the app signs up without a
// code and doesn't offer what needs an email. ai_model is the model of the AI
// check, which the homepage's example shows; it is missing when this build has
// no AI check.
func (a *authGate) view(r *http.Request) map[string]any {
	v := map[string]any{"required": true, "authenticated": false, "account": nil, "mail": !a.store.MailOff}
	if model := a.aiModel.current(r.Context()); model != "" {
		v["ai_model"] = model
	}
	if account, ok := a.session(r); ok {
		v["authenticated"] = true
		v["account"] = account
	}
	return v
}

// mailOK refuses a request that needs an email while email is switched off,
// with 503 mail.off, before it checks anything else. ok is false when the
// request is answered.
func (a *authGate) mailOK(w http.ResponseWriter, r *http.Request) bool {
	if !a.store.MailOff {
		return true
	}
	apiError(w, r, http.StatusServiceUnavailable, store.ErrMailOff)
	return false
}

// mailBudgetOK refuses a request whose email the budget has no room for
// (#106), with 429 mail.budget. It asks before anything is looked up, so the
// answer is the same for every address, also one that would get no email.
// Call it after mailOK: while email is off nothing is counted. ok is false
// when the request is answered.
func (a *authGate) mailBudgetOK(w http.ResponseWriter, r *http.Request, group store.MailGroup) bool {
	room, err := a.store.MailBudgetRoom(r.Context(), group, time.Now())
	if err != nil {
		slog.Error("email budget", "error", err)
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return false
	}
	if !room {
		mailBudgetFull(w, r)
	}
	return room
}

// mailBudgetFull answers 429 mail.budget: try again in an hour.
func mailBudgetFull(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "3600")
	apiError(w, r, http.StatusTooManyRequests, store.ErrMailBudget)
}

// attempt counts a sign-in attempt of client ip before its password is
// checked, so attempts sent at once are counted too, and reports whether it
// must wait: the attempt after loginAttempts in a row locks the client (its
// IPv4 address or IPv6 /64) out for a minute, and over IPv6 the attempt after
// wideFactor times as many locks its /48 (limitKeys).
func (a *authGate) attempt(r *http.Request, ip string, now time.Time) (bool, error) {
	// Rows of clients that went quiet go now and then.
	_ = a.store.Queries.DeleteOldLoginAttempts(r.Context(), now.Add(-2*time.Hour))
	locked := false
	for _, c := range limitKeys(ip, loginAttempts) {
		l, err := a.store.Queries.LoginAttempt(r.Context(), db.LoginAttemptParams{
			Ip: c.key, Now: now, MaxAttempts: int32(c.max), LockedUntil: now.Add(loginLockout), ForgetBefore: now.Add(-loginForget),
		})
		if err != nil {
			return false, err
		}
		locked = locked || l
	}
	return locked, nil
}

// refund takes back one attempt of client ip: a right password, or a request
// that hashed nothing.
func (a *authGate) refund(r *http.Request, ip string) {
	for _, c := range limitKeys(ip, loginAttempts) {
		_ = a.store.Queries.LoginSucceeded(r.Context(), c.key)
	}
}

// locked reports whether client ip is locked out, without counting.
func (a *authGate) locked(r *http.Request, ip string, now time.Time) (bool, error) {
	for _, c := range limitKeys(ip, loginAttempts) {
		l, err := a.store.Queries.LoginLocked(r.Context(), db.LoginLockedParams{Ip: c.key, Now: timePtr(now)})
		if err != nil || l {
			return l, err
		}
	}
	return false, nil
}

// signupAllowed limits each client to a few new accounts per hour, and its
// IPv6 /48 to wideFactor times as many.
func (a *authGate) signupAllowed(r *http.Request, ip string, now time.Time) (bool, error) {
	allowed := true
	for _, c := range limitKeys(ip, signupsPerHour) {
		n, err := a.store.Queries.CountSignup(r.Context(), db.CountSignupParams{Ip: c.key, Now: &now, WindowStart: timePtr(now.Add(-time.Hour))})
		if err != nil {
			return false, err
		}
		allowed = allowed && n <= int32(c.max)
	}
	return allowed, nil
}

func timePtr(t time.Time) *time.Time { return &t }

// startSession signs user in. checked is the password hash a sign-in checked:
// the session is only made while that is still the account's, so a password
// reset that ran meanwhile ends this sign-in too. Sign-up passes nil.
func (a *authGate) startSession(w http.ResponseWriter, r *http.Request, user string, checked []byte) bool {
	token, next, err := newSession()
	if err != nil {
		apiError(w, r, 500, i18n.E("web.something_wrong"))
		return false
	}
	_ = a.store.Queries.DeleteExpiredSessions(r.Context(), next.CreatedAt)
	if checked == nil {
		if err := a.store.Queries.CreateSession(r.Context(), db.CreateSessionParams{TokenHash: next.Hash, UserID: store.UserParam(user), CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt}); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return false
		}
	} else {
		made, err := a.store.Queries.CreateSessionIfPassword(r.Context(), db.CreateSessionIfPasswordParams{TokenHash: next.Hash, UserID: user, PasswordHash: checked, CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt})
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return false
		}
		if made == 0 {
			// The password changed while this sign-in checked the old one.
			apiError(w, r, 401, i18n.E("web.signin_incorrect"))
			return false
		}
	}
	a.useSession(w, r, token)
	return true
}

// newSession makes a session token for this browser. Only its hash is
// stored; an account page action saves it in its own transaction (#17).
func newSession() (string, store.NewSession, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", store.NewSession{}, err
	}
	token := hex.EncodeToString(random)
	now := time.Now()
	return token, store.NewSession{Hash: hashToken(token), CreatedAt: now, ExpiresAt: now.Add(sessionLifetime)}, nil
}

// useSession sets the cookie of a session that is saved. The rest of this
// request sees it.
// The session this browser had before ends (#113): signing in again doesn't
// leave it behind. After a password change or Overal uitloggen it is gone
// already.
func (a *authGate) useSession(w http.ResponseWriter, r *http.Request, token string) {
	if old, err := r.Cookie(sessionCookie); err == nil && old.Value != "" && old.Value != token {
		if err := a.store.Queries.DeleteSession(r.Context(), hashToken(old.Value)); err != nil {
			slog.Warn("end the browser's previous session", "error", err)
		}
	}
	a.setCookie(w, r, token, int(sessionLifetime/time.Second))
	r.Header.Del("Cookie")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
}

// knownNetwork notes a sign-in to email from this client's network: the
// network is known for the address (#109). A failure only logs.
func (a *authGate) knownNetwork(r *http.Request, email string) {
	if err := a.store.KnownNetwork(r.Context(), email, networkKey(a.front.clientIP(r)), time.Now()); err != nil {
		slog.Warn("known network not noted", "error", err)
	}
}

func registerAuthRoutes(rt *routes, a *authGate) {
	rt.open("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.view(r))
	})
	rt.open("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Username string `json:"username"`
			Password string `json:"password"`
			// Restore a deleted account (#17); asked after a 409.
			Restore bool `json:"restore"`
		}
		if !readBody(w, r, &in) {
			return
		}
		ip, now := a.front.clientIP(r), time.Now()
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
		signIn, ok := a.store.CheckSignIn(in.Username, in.Password)
		release()
		if !ok {
			time.Sleep(time.Second)
			apiError(w, r, 401, i18n.E("web.signin_incorrect"))
			return
		}
		// Only the right password learns the account is blocked, and it doesn't
		// clear the attempts before it: a blocked account is no way in. Before
		// the restore, so a blocked account that was deleted stays deleted.
		if signIn.BlockedAt != nil {
			apiError(w, r, http.StatusForbidden, store.ErrAccountBlocked)
			return
		}
		// This attempt no longer counts; the wrong ones before it still do.
		a.refund(r, ip)
		var restored map[string]int
		if signIn.DeletedAt != nil {
			// Only someone with the password learns the account was deleted.
			if !in.Restore {
				lang := i18n.FromRequest(r)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusConflict)
				// restorable: still within store.RestoreWindow (#113).
				writeJSON(w, map[string]any{"error": store.ErrAccountDeleted.Text(lang), "code": store.ErrAccountDeleted.Key, "deleted_at": signIn.DeletedAt,
					"restorable": store.Restorable(*signIn.DeletedAt, now)})
				return
			}
			back, held, err := a.restore(r.Context(), signIn.ID, now)
			switch {
			case errors.Is(err, store.ErrNoAccount):
				// Another request restored it a moment ago (a double click):
				// it is back, so this one just signs in.
			case errors.Is(err, store.ErrRestoreExpired):
				apiError(w, r, http.StatusConflict, err)
				return
			case err != nil:
				slog.Error("restore account", "user_id", signIn.ID, "error", err)
				apiError(w, r, 500, i18n.E("web.something_wrong"))
				return
			default:
				slog.Info("account restored", "user_id", signIn.ID, "products", back, "kept_archived", held)
				restored = map[string]int{"products": back, "kept_archived": held}
			}
		}
		if a.startSession(w, r, signIn.ID, signIn.Hash) {
			a.knownNetwork(r, in.Username)
			view := a.view(r)
			if restored != nil {
				view["restored"] = restored
			}
			writeJSON(w, view)
		}
	})
	// The language switch, signed in: the account keeps the choice, for the
	// app, the alerts and the emails. The browser keeps it in the lang cookie.
	rt.user("PUT /api/account/language", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Language string `json:"language"`
		}
		if !readBody(w, r, &in) {
			return
		}
		lang, ok := i18n.Parse(in.Language)
		if !ok {
			apiError(w, r, 400, i18n.E("web.language_invalid"))
			return
		}
		if err := a.store.SetLanguage(r.Context(), account.ID, lang); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, a.view(r))
	})
	rt.user("POST /api/logout", func(w http.ResponseWriter, r *http.Request, _ store.Account) {
		if !emptyBody(w, r) {
			return
		}
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			_ = a.store.Queries.DeleteSession(r.Context(), hashToken(cookie.Value))
		}
		a.setCookie(w, r, "", -1)
		r.Header.Del("Cookie")
		writeJSON(w, a.view(r))
	})
}
