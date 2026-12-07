package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

var pathValue = regexp.MustCompile(`\{[a-z]+\}`)

// requestFor is a request that matches a route's pattern.
func requestFor(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, pathValue.ReplaceAllString(path, "0192f3a4-0000-7000-8000-000000000001")
}

// Walks every route of the app. A route for signed-in accounts refuses a visitor,
// and a route for admins refuses a normal account. A new route under a shared
// prefix fails here until it is an admin one.
func TestEveryRouteHasAnAccessLevel(t *testing.T) {
	m := testManager(t)
	f, err := frontFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	rt := appRoutes(m, newAuthGate(m.Store, f))
	if len(rt.levels) == 0 {
		t.Fatal("no routes")
	}
	h := AppHandler(m)
	user, err := m.Store.CreateAccount("user@example.com", "long enough password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	normal, token := signedIn(h, cookie), csrfFor(cookie)
	open := []string{}
	for pattern, level := range rt.levels {
		method, path := requestFor(pattern)
		switch level {
		case accessOpen:
			open = append(open, pattern)
		case accessUser, accessAdmin:
			// With no CSRF token: a visitor is told to sign in first.
			if got := apiRequest(h, method, path, "{}", "", ""); got.Code != 401 {
				t.Errorf("%s without an account: %d, want 401", pattern, got.Code)
			}
		default:
			t.Errorf("%s has no access level", pattern)
		}
		if level == accessAdmin {
			got := apiRequest(normal, method, path, "{}", token, "")
			if got.Code != 403 || !strings.Contains(got.Body.String(), "Alleen beheerders") {
				t.Errorf("%s as a normal account: %d %s, want 403", pattern, got.Code, got.Body)
			}
		}
		for _, shared := range []string{"/api/telegram", "/api/ai", "/api/marktplaats", "/api/messages", "/api/resume", "/api/admin"} {
			if (path == shared || strings.HasPrefix(path, shared+"/")) && level != accessAdmin {
				t.Errorf("%s changes what all accounts share, so it must be an admin route", pattern)
			}
		}
	}
	slices.Sort(open)
	want := []string{"GET /", "GET /ai-agents.md", "GET /api/session", "GET /en/ai-agents.md", "GET /healthz", "GET /llms.txt", "POST /api/code/start", "POST /api/code/verify", "POST /api/contact", "POST /api/email-change/check", "POST /api/email-change/confirm", "POST /api/email-change/undo", "POST /api/email-change/undo/check", "POST /api/login", "POST /api/password-reset", "POST /api/password-reset/check", "POST /api/password-reset/confirm", "POST /api/signup", "POST /api/signup/link/check", "POST /api/signup/link/confirm", "POST /api/signup/resend", "POST /api/signup/verify"}
	if !slices.Equal(open, want) {
		t.Errorf("open routes %q, want %q", open, want)
	}
}

// Routes only go in through open, user and admin, so the walk above sees them
// all: the mux is out of bounds for every other file of this package.
func TestRoutesAreOnlyAddedWithALevel(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "accounts.go" {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"mux.Handle", "NewServeMux", "http.Handle(", "http.HandleFunc("} {
			if strings.Contains(string(source), banned) {
				t.Errorf("%s uses %s: add the route with rt.open, rt.user or rt.admin", name, banned)
			}
		}
	}
}

// In production the web app's own store serves no watch: everything goes through
// the watch of the account that asks. Most tests here give it one, so this walks
// the routes the way production runs them.
func TestAppWorksWithoutADefaultWatch(t *testing.T) {
	t.Setenv("APP_HOSTS", "")
	t.Setenv("APP_TRUSTED_PROXIES", "")
	s := testStore(t)
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	if s.WatchID != "" {
		t.Fatalf("the app started on watch %s", s.WatchID)
	}
	execSQL(t, s, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('scraper-1', now())`)
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		w := apiRequest(h, method, path, body, token, "")
		if w.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	var view monitor.SettingsView
	if err := json.Unmarshal(call("POST", "/api/track", `{"prompt":"Mac mini M4 onder €400"}`, 201), &view); err != nil {
		t.Fatal(err)
	}
	var dash monitor.DashboardView
	if err := json.Unmarshal(call("GET", "/api/watches", "", 200), &dash); err != nil || len(dash.Watches) != 1 || dash.Watches[0].ID != view.ID {
		t.Fatalf("dashboard: %+v, %v", dash.Watches, err)
	}
	watch := "/api/watches/" + view.ID
	for _, path := range []string{watch, watch + "/status", watch + "/deals", watch + "/deals?view=overview", watch + "/history", "/api/messages", "/api/ai", "/api/marktplaats/account"} {
		call("GET", path, "", 200)
	}
	// A new product is in the line already: Check nu says a check is coming
	// (#105). Once it has been checked, Check nu asks for one.
	call("POST", watch+"/check", "{}", 409)
	execSQL(t, m.Store, `UPDATE watches SET last_success_at = now() - interval '10 minutes', next_poll_at = now() - interval '1 minute' WHERE id = $1`, view.ID)
	call("POST", watch+"/check", "{}", 202)
	body, _ := json.Marshal(map[string]any{"config": view.Config, "revision": view.Revision})
	if err := json.Unmarshal(call("PUT", watch, string(body), 200), &view); err != nil {
		t.Fatal(err)
	}
	call("POST", watch+"/archive", `{"revision":`+jsonInt(view.Revision)+`}`, 200)
	call("POST", watch+"/restore", `{"revision":`+jsonInt(view.Revision+1)+`}`, 200)
	var job store.PriceCheck
	if err := json.Unmarshal(call("POST", "/api/price-check", `{"query":"Mac mini M4"}`, 202), &job); err != nil {
		t.Fatal(err)
	}
	call("GET", "/api/price-check/"+job.ID, "", 200)
	m.TelegramBase = newFakeBotAPI(t).URL
	call("PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, 200)
	call("POST", "/api/resume", "{}", 200)
}

// A route added to the mux without going through a level is refused, and a
// handler that gets no account runs as nobody.
func TestRoutesAreDeniedByDefault(t *testing.T) {
	rt := newRoutes()
	rt.mux.HandleFunc("GET /forgot-a-level", func(http.ResponseWriter, *http.Request) { t.Error("the handler ran") })
	r := httptest.NewRequest("GET", "http://localhost/forgot-a-level", nil)
	admin := withAccount(r, store.Account{ID: "a", Role: store.RoleAdmin})
	for name, request := range map[string]*http.Request{"a visitor": r, "an admin": admin} {
		if status, err := rt.check(request); status != 403 || err == nil {
			t.Errorf("%s: %d %v", name, status, err)
		}
	}
	if status, err := rt.check(httptest.NewRequest("GET", "http://localhost/no-such-route", nil)); status != 0 || err != nil {
		t.Errorf("no route: %d %v; the mux should answer", status, err)
	}

	ran := false
	rt.user("GET /needs-account", func(http.ResponseWriter, *http.Request, store.Account) { ran = true })
	w := httptest.NewRecorder()
	rt.mux.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/needs-account", nil))
	if w.Code != 401 || ran {
		t.Fatalf("a request without an account: %d, handler ran: %v", w.Code, ran)
	}
}

func TestSessionShowsTheRoleAsItIsNow(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	b := newBrowser(h, "")
	signup := signUp(t, m, b, "ann@example.com", "long enough pw")
	if signup.Code != 200 || !strings.Contains(signup.Body.String(), `"account":{"email":"ann@example.com","role":"user","language":"nl"}`) {
		t.Fatal(signup.Code, signup.Body.String())
	}
	if strings.Contains(signup.Body.String(), "owner") || strings.Contains(signup.Body.String(), `"id"`) {
		t.Fatal(signup.Body.String())
	}
	ann := signedIn(h, b.cookies[sessionCookie])
	if w := apiRequest(ann, "GET", "/api/ai", "", "", ""); w.Code != 403 {
		t.Fatalf("a normal account reached an admin route: %d", w.Code)
	}
	// make-admin takes effect at once, without signing out.
	if _, err := store.MakeAdmin(t.Context(), m.Store.DB, "ann@example.com"); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(ann, "GET", "/api/session", "", "", ""); !strings.Contains(w.Body.String(), `"role":"admin"`) {
		t.Fatal(w.Body.String())
	}
	if w := apiRequest(ann, "GET", "/api/ai", "", "", ""); w.Code != 200 {
		t.Fatalf("a new admin was refused: %d", w.Code)
	}
}

// The old owner login's sessions, from a copy of the previous release during a
// deploy, sign in nobody.
func TestSessionWithoutAnAccountSignsInNobody(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	cookie := strings.Repeat("a", 64)
	execSQL(t, m.Store, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, NULL, now() + interval '1 hour')`, hashToken(cookie))
	for _, path := range []string{"/api/watches", "/api/ai"} {
		if w := apiRequest(signedIn(h, cookie), "GET", path, "", "", ""); w.Code != 401 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

// A signed-out visitor gets the 404 for a page that doesn't exist, not "sign in".
func TestUnknownPathIsNotFoundForVisitors(t *testing.T) {
	h := AppHandler(testManager(t))
	for _, path := range []string{"/bestaat-niet", "/api/bestaat-niet"} {
		if w := apiRequest(h, "GET", path, "", "", ""); w.Code != 404 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

// How often is no setting: whatever a client sends, a product is saved to be
// checked every 5 minutes.
func TestEveryProductIsCheckedEveryFiveMinutes(t *testing.T) {
	t.Setenv("APP_HOSTS", "")
	t.Setenv("APP_TRUSTED_PROXIES", "")
	s := testStore(t)
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	save := func(method, path string, interval int, revision int64, want int) monitor.SettingsView {
		t.Helper()
		cfg := config.DefaultConfig()
		cfg.Search.Query = "Mac mini"
		cfg.Monitor.IntervalSeconds = interval
		input := map[string]any{"config": cfg}
		if method == "PUT" {
			input["revision"] = revision
		}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		w := apiRequest(h, method, path, string(body), token, "")
		if w.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		var view monitor.SettingsView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if got := view.Config.Monitor.IntervalSeconds; got != config.CheckEverySeconds {
			t.Fatalf("%s %s with %d seconds saved %d", method, path, interval, got)
		}
		return view
	}
	view := save("POST", "/api/watches", 60, 0, 201)
	view = save("PUT", "/api/watches/"+view.ID, 3600, view.Revision, 200)
	// Not even one outside the range the setting used to allow is refused.
	save("PUT", "/api/watches/"+view.ID, 0, view.Revision, 200)
}
