package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
)

// testUser makes an account to sign in with.
func testUser(t *testing.T, m *monitor.Manager) {
	t.Helper()
	if _, err := m.Store.CreateAccount("karsten@example.com", "correct horse battery", i18n.NL); err != nil {
		t.Fatal(err)
	}
}

func TestSignInProtectsEveryDataRoute(t *testing.T) {
	m := testManager(t)
	testUser(t, m)
	h := AppHandler(m)
	if got := apiRequest(h, "GET", "/api/watches", "", "", ""); got.Code != 401 {
		t.Fatalf("unauthenticated read returned %d", got.Code)
	}
	if got := apiRequest(h, "GET", "/healthz", "", "", ""); got.Code != 200 {
		t.Fatalf("health check requires sign-in: %d", got.Code)
	}
	if got := apiRequest(h, "GET", "/", "", "", ""); got.Code != 200 {
		t.Fatalf("app shell requires sign-in: %d", got.Code)
	}
	for _, page := range []string{"/starten", "/account-maken", "/inloggen", "/koppelen", "/account", "/wachtwoord-vergeten", "/nieuw-wachtwoord"} {
		if got := apiRequest(h, "GET", page, "", "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `<div id="root">`) {
			t.Fatalf("%s did not serve the app shell: %d", page, got.Code)
		}
	}
	if got := apiRequest(h, "GET", "/starten/extra", "", "", ""); got.Code == 200 {
		t.Fatalf("unknown page served the app shell: %d", got.Code)
	}
	// The homepage draws its products; the photos it used to show are gone.
	if got := apiRequest(h, "GET", "/assets/products/ps5.jpg", "", "", ""); got.Code == 200 {
		t.Fatalf("old homepage photo is still served: %d", got.Code)
	}
	for path, kind := range map[string]string{"/favicon.ico": "image/", "/assets/icon.svg": "image/svg+xml", "/assets/logo.svg": "image/svg+xml", "/assets/apple-touch-icon.png": "image/png"} {
		if got := apiRequest(h, "GET", path, "", "", ""); got.Code != 200 || !strings.HasPrefix(got.Header().Get("Content-Type"), kind) {
			t.Fatalf("%s needs sign-in or has the wrong type: %d %s", path, got.Code, got.Header().Get("Content-Type"))
		}
	}
	for _, path := range []string{"/assets/marktplaats-logo.svg", "/assets/marktplaats-icon.svg"} {
		if got := apiRequest(h, "GET", path, "", "", ""); got.Code == 200 {
			t.Fatalf("old logo %s is still served", path)
		}
	}
	session := apiRequest(h, "GET", "/api/session", "", "", "")
	token := session.Header().Get("X-CSRF-Token")
	if token == "" || !strings.Contains(session.Body.String(), `"authenticated":false`) || !strings.Contains(session.Body.String(), `"required":true`) {
		t.Fatal(session.Body.String())
	}
	if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"correct horse battery"}`, "", ""); got.Code != 403 {
		t.Fatalf("login without CSRF token returned %d", got.Code)
	}
	if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"wrong password!!"}`, token, ""); got.Code != 401 || len(got.Result().Cookies()) != 0 {
		t.Fatalf("wrong password returned %d with %d cookies", got.Code, len(got.Result().Cookies()))
	}
	login := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"correct horse battery"}`, token, "")
	if login.Code != 200 {
		t.Fatal(login.Body.String())
	}
	cookies := login.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/" || len(cookies[0].Value) != 64 {
		t.Fatalf("unexpected cookie %+v", cookies)
	}
	// Signing in hands out the CSRF token of the new session.
	sessionToken := login.Header().Get("X-CSRF-Token")
	if sessionToken == "" || sessionToken == token {
		t.Fatal("no new CSRF token for the session")
	}
	handler := h
	withCookie := func(method, path, body, csrf, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if got := withCookie("GET", "/api/watches", "", "", cookies[0].Value); got.Code != 200 {
		t.Fatalf("signed-in read returned %d: %s", got.Code, got.Body.String())
	}
	if got := withCookie("GET", "/api/watches", "", "", strings.Repeat("0", 64)); got.Code != 401 {
		t.Fatalf("forged cookie returned %d", got.Code)
	}
	// Sessions live in the database and CSRF tokens need no state, so another
	// web copy (or a restart) accepts both.
	handler = AppHandler(m)
	if got := withCookie("GET", "/api/watches", "", "", cookies[0].Value); got.Code != 200 || got.Header().Get("X-CSRF-Token") != sessionToken {
		t.Fatalf("session lost on another copy: %d", got.Code)
	}
	if got := withCookie("POST", "/api/logout", `{}`, token, cookies[0].Value); got.Code != 403 {
		t.Fatalf("the signed-out token was accepted for a session: %d", got.Code)
	}
	logout := withCookie("POST", "/api/logout", `{}`, sessionToken, cookies[0].Value)
	if logout.Code != 200 || logout.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal(logout.Body.String())
	}
	if got := withCookie("GET", "/api/watches", "", "", cookies[0].Value); got.Code != 401 {
		t.Fatalf("signed-out cookie still accepted: %d", got.Code)
	}
}
func TestSignInLocksOutAfterRepeatedFailures(t *testing.T) {
	m := testManager(t)
	testUser(t, m)
	// The count is in Postgres: failures on two web copies add up.
	copies := []http.Handler{AppHandler(m), AppHandler(m)}
	token := apiRequest(copies[0], "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for i := 0; i < loginAttempts; i++ {
		if got := apiRequest(copies[i%2], "POST", "/api/login", `{"username":"karsten@example.com","password":"wrong password!!"}`, token, ""); got.Code != 401 {
			t.Fatalf("attempt %d returned %d", i, got.Code)
		}
	}
	for _, h := range copies {
		if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"correct horse battery"}`, token, ""); got.Code != 429 {
			t.Fatalf("locked-out login returned %d", got.Code)
		}
	}
	// Five new accounts an hour per IP, over all copies.
	for i := range signupsPerHour + 1 {
		body := fmt.Sprintf(`{"email":"user%d@example.com","password":"long enough password"}`, i)
		want := 202
		if i == signupsPerHour {
			want = 429
		}
		if got := apiRequest(copies[i%2], "POST", "/api/signup", body, token, ""); got.Code != want {
			t.Fatalf("signup %d returned %d: %s", i, got.Code, got.Body.String())
		}
	}
}

// Signing in to your own account between guesses at someone else's doesn't
// clear the guesses (#102): the right password takes back only its own
// attempt. Five correct sign-ins in a row still all work.
func TestSignInOwnAccountDoesNotResetTheLockout(t *testing.T) {
	m := testManager(t)
	testUser(t, m)
	if _, err := m.Store.CreateAccount("attacker@example.com", "attacker password!", i18n.NL); err != nil {
		t.Fatal(err)
	}
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	login := func(user, password string) int {
		return apiRequest(h, "POST", "/api/login", fmt.Sprintf(`{"username":%q,"password":%q}`, user, password), token, "").Code
	}
	for i := range loginAttempts + 1 {
		if got := login("attacker@example.com", "attacker password!"); got != 200 {
			t.Fatalf("right password %d: %d", i, got)
		}
	}
	var seen []int
	for range 3 {
		for range loginAttempts - 1 {
			seen = append(seen, login("karsten@example.com", "a guess, wrong"))
		}
		seen = append(seen, login("attacker@example.com", "attacker password!"))
	}
	wrong := 0
	for _, code := range seen {
		if code == 401 {
			wrong++
		}
	}
	if wrong > loginAttempts {
		t.Fatalf("%d wrong passwords checked between own sign-ins (%v), want at most %d", wrong, seen, loginAttempts)
	}
}

// Wrong passwords stop counting after a quiet quarter of an hour.
func TestSignInFailuresAreForgotten(t *testing.T) {
	m := testManager(t)
	testUser(t, m)
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for range loginAttempts - 1 {
		if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"wrong password!!"}`, token, ""); got.Code != 401 {
			t.Fatalf("wrong password: %d", got.Code)
		}
	}
	execSQL(t, m.Store, `UPDATE login_attempts SET failures_at = now() - interval '16 minutes', updated_at = now() - interval '16 minutes'`)
	for range loginAttempts - 1 {
		if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"wrong password!!"}`, token, ""); got.Code != 401 {
			t.Fatalf("wrong password after a quiet quarter: %d, want 401", got.Code)
		}
	}
}

// The quiet quarter counts from the last sign-in attempt, not from the last
// sign-up, contact message or password reset of the address (#121): those
// keep the row fresh but don't keep its failures. Both keys of an IPv6
// client are checked: its /64 and, with wideFactor times the limit, its /48.
func TestSignInFailuresAreForgottenDespiteOtherUse(t *testing.T) {
	m := testManager(t)
	q := m.Store.Queries
	ctx := t.Context()
	start := time.Now()
	for _, c := range limitKeys("2001:db8:1:2::7", loginAttempts) {
		attempt := func(now time.Time) bool {
			l, err := q.LoginAttempt(ctx, db.LoginAttemptParams{
				Ip: c.key, Now: now, MaxAttempts: int32(c.max), LockedUntil: now.Add(loginLockout), ForgetBefore: now.Add(-loginForget),
			})
			if err != nil {
				t.Fatal(err)
			}
			return l
		}
		for i := range c.max {
			if attempt(start) {
				t.Fatalf("%s: attempt %d locked", c.key, i+1)
			}
		}
		// A sign-up, contact message or password reset every few minutes
		// keeps updated_at fresh.
		for minutes := 5; minutes <= 20; minutes += 5 {
			at := start.Add(time.Duration(minutes) * time.Minute)
			window := timePtr(at.Add(-time.Hour))
			var err error
			switch minutes % 15 {
			case 5:
				_, err = q.CountSignup(ctx, db.CountSignupParams{Ip: c.key, Now: &at, WindowStart: window})
			case 10:
				_, err = q.CountContactRequest(ctx, db.CountContactRequestParams{Ip: c.key, Now: &at, WindowStart: window})
			default:
				_, err = q.CountResetRequest(ctx, db.CountResetRequestParams{Ip: c.key, Now: &at, WindowStart: window})
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		later := start.Add(loginForget + 6*time.Minute)
		for i := range c.max {
			if attempt(later) {
				t.Fatalf("%s: attempt %d after a quiet quarter locked: the old failures still count", c.key, i+1)
			}
		}
		// Within the quarter they do count: one more locks.
		if !attempt(later.Add(time.Minute)) {
			t.Fatalf("%s: attempt %d in a row didn't lock", c.key, c.max+1)
		}
		// During the lockout an attempt keeps the lockout and failures_at.
		failuresAt := func() time.Time {
			var at time.Time
			if err := m.Store.DB.QueryRow(ctx, `SELECT failures_at FROM login_attempts WHERE ip = $1`, c.key).Scan(&at); err != nil {
				t.Fatal(err)
			}
			return at
		}
		before := failuresAt()
		if !attempt(later.Add(time.Minute + loginLockout/2)) {
			t.Fatalf("%s: unlocked during the lockout", c.key)
		}
		if after := failuresAt(); !after.Equal(before) {
			t.Fatalf("%s: an attempt during the lockout moved failures_at from %v to %v", c.key, before, after)
		}
	}
}

// Failures counted by a build before 00041 have no failures_at: they still
// count while the row is fresh, so a rollout doesn't hand out new tries (#121).
func TestSignInFailuresOfAnOlderBuildCount(t *testing.T) {
	m := testManager(t)
	q := m.Store.Queries
	ctx := t.Context()
	now := time.Now()
	execSQL(t, m.Store, `INSERT INTO login_attempts (ip, failures, updated_at) VALUES ('192.0.2.10', $1, now())`, loginAttempts)
	l, err := q.LoginAttempt(ctx, db.LoginAttemptParams{
		Ip: "192.0.2.10", Now: now, MaxAttempts: loginAttempts, LockedUntil: now.Add(loginLockout), ForgetBefore: now.Add(-loginForget),
	})
	if err != nil || !l {
		t.Fatalf("attempt after %d failures of an older build: locked %v %v, want locked", loginAttempts, l, err)
	}
}

// A row a sign-up made has no failures_at: its first sign-in attempt counts
// as the first, and the lockout comes after the usual number (#121).
func TestSignInAfterASignUpCountsFromOne(t *testing.T) {
	m := testManager(t)
	q := m.Store.Queries
	ctx := t.Context()
	now := time.Now()
	if _, err := q.CountSignup(ctx, db.CountSignupParams{Ip: "192.0.2.9", Now: &now, WindowStart: timePtr(now.Add(-time.Hour))}); err != nil {
		t.Fatal(err)
	}
	for i := range loginAttempts + 1 {
		l, err := q.LoginAttempt(ctx, db.LoginAttemptParams{
			Ip: "192.0.2.9", Now: now, MaxAttempts: loginAttempts, LockedUntil: now.Add(loginLockout), ForgetBefore: now.Add(-loginForget),
		})
		if err != nil {
			t.Fatal(err)
		}
		if want := i == loginAttempts; l != want {
			t.Fatalf("attempt %d: locked %v, want %v", i+1, l, want)
		}
	}
}

// The old .env login is gone: with both variables set, those credentials sign
// in nobody, and a request without a session is refused, not run as an owner.
func TestOldOwnerLoginNoLongerWorks(t *testing.T) {
	m := testManager(t)
	t.Setenv("APP_USERNAME", "karsten")
	t.Setenv("APP_PASSWORD", "correct horse battery")
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	if got := apiRequest(h, "POST", "/api/login", `{"username":"karsten","password":"correct horse battery"}`, token, ""); got.Code != 401 {
		t.Fatalf("the .env login signed in: %d", got.Code)
	}
	t.Setenv("APP_USERNAME", "")
	t.Setenv("APP_PASSWORD", "")
	h = AppHandler(m)
	if got := apiRequest(h, "GET", "/api/watches", "", "", ""); got.Code != 401 {
		t.Fatalf("no credentials configured, and a visitor got %d", got.Code)
	}
}

// Attempts sent at the same time are counted before their passwords are
// checked, so they cannot get around the lockout.
func TestSignInLockoutCountsParallelAttempts(t *testing.T) {
	roomyHashes(t)
	m := testManager(t)
	testUser(t, m)
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	codes := make([]int, 2*loginAttempts)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			codes[i] = apiRequest(h, "POST", "/api/login", `{"username":"karsten@example.com","password":"wrong password!!"}`, token, "").Code
		})
	}
	wg.Wait()
	wrong := 0
	for _, code := range codes {
		if code == 401 {
			wrong++
		} else if code != 429 {
			t.Fatalf("unexpected status %d", code)
		}
	}
	if wrong != loginAttempts {
		t.Fatalf("%d passwords checked at once, want %d", wrong, loginAttempts)
	}
}

func TestLimitKeyGroupsIPv6PerSubscriber(t *testing.T) {
	for ip, want := range map[string]string{
		"203.0.113.9":          "203.0.113.9",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::1": "2001:db8:1:2::/64",
		"not-an-ip":            "not-an-ip",
	} {
		if got := limitKey(ip); got != want {
			t.Errorf("limitKey(%q) = %q, want %q", ip, got, want)
		}
	}
}

// The sign-in lockout counts the client (an IPv4 address or an IPv6 /64), and
// over IPv6 also its /48 with wideFactor times as many attempts (#102): one
// person doesn't lock out the others in a /48, and can't rotate /64s either.
func TestSignInLockoutCountsAnIPv6Network(t *testing.T) {
	roomyHashes(t)
	m := testManager(t)
	testUser(t, m)
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	from := func(remote string) int {
		r := httptest.NewRequest("POST", "http://localhost/api/login", strings.NewReader(`{"username":"karsten@example.com","password":"wrong password!!"}`))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	parallel := func(remotes []string) []int {
		codes := make([]int, len(remotes))
		var wg sync.WaitGroup
		for i, remote := range remotes {
			wg.Go(func() { codes[i] = from(remote) })
		}
		wg.Wait()
		return codes
	}
	// One /64 is locked after loginAttempts; another /64 of the /48 isn't.
	var same []string
	for range loginAttempts {
		same = append(same, "[2001:db8:1:1::1]:4000")
	}
	for _, code := range parallel(same) {
		if code != 401 {
			t.Fatalf("attempts from one /64: %d", code)
		}
	}
	if got := from("[2001:db8:1:1::2]:4000"); got != 429 {
		t.Fatalf("the same /64 again: %d, want 429", got)
	}
	if got := from("[2001:db8:1:2::1]:4000"); got != 401 {
		t.Fatalf("a neighbour in the same /48: %d, want 401", got)
	}
	// Rotating /64s: the /48 is locked after wideFactor times as many.
	var rotating []string
	for i := range loginAttempts*wideFactor - loginAttempts - 2 {
		rotating = append(rotating, fmt.Sprintf("[2001:db8:1:%x::1]:4000", 0x100+i))
	}
	parallel(rotating)
	if got := from("[2001:db8:1:ffff::1]:4000"); got != 429 {
		t.Fatalf("a fresh /64 after %d attempts in its /48: %d, want 429", loginAttempts*wideFactor, got)
	}
	if got := from("[2001:db8:2::1]:4000"); got != 401 {
		t.Fatalf("another /48: %d, want 401", got)
	}
}

func TestLimitKeys(t *testing.T) {
	for ip, want := range map[string][]limitCounter{
		"203.0.113.9":          {{"203.0.113.9", 5}},
		"::ffff:203.0.113.9":   {{"203.0.113.9", 5}},
		"2001:db8:1:2:3:4:5:6": {{"2001:db8:1:2::/64", 5}, {"2001:db8:1::/48", 5 * wideFactor}},
		"not-an-ip":            {{"not-an-ip", 5}},
	} {
		got := limitKeys(ip, 5)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("limitKeys(%q) = %v, want %v", ip, got, want)
		}
	}
	if got := wideKey("2001:db8:1:ff00::1"); got != "2001:db8:1::/48" {
		t.Errorf("wideKey: %q", got)
	}
}

// Sign-ups: 5 an hour per /64, and wideFactor times as many per /48 (#92).
func TestSignupLimitCountsAnIPv6Network(t *testing.T) {
	m := testManager(t)
	a := newAuthGate(m.Store, front{})
	r := httptest.NewRequest("POST", "http://localhost/api/signup", nil)
	now := time.Now()
	allowed := func(ip string) bool {
		ok, err := a.signupAllowed(r, ip, now)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for i := range signupsPerHour {
		if !allowed("2001:db8:5:1::1") {
			t.Fatalf("sign-up %d from one /64 refused", i)
		}
	}
	if allowed("2001:db8:5:1::2") {
		t.Fatal("one sign-up past the /64's limit allowed")
	}
	n := signupsPerHour + 1
	for i := 0; n < signupsPerHour*wideFactor; i++ {
		allowed(fmt.Sprintf("2001:db8:5:%x::1", 0x100+i))
		n++
	}
	if allowed("2001:db8:5:ffff::1") {
		t.Fatal("a fresh /64 after the /48's limit allowed")
	}
	if !allowed("2001:db8:6::1") {
		t.Fatal("another /48 refused")
	}
}
