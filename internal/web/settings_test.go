package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// testManager returns the manager of a watch of the test admin, on fresh
// databases, without Telegram.
func testManager(t *testing.T) *monitor.Manager {
	t.Helper()
	t.Setenv("APP_HOSTS", "")
	t.Setenv("APP_TRUSTED_PROXIES", "")
	s := testStore(t)
	ensureWatch(t, s, manualTestConfig())
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustView(t *testing.T, m *monitor.Manager) monitor.SettingsView {
	t.Helper()
	v, err := m.View()
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func apiRequest(h http.Handler, method, path, body, token, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", token)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A write from another origin is refused, with or without the CSRF token. The
// token before sign-in is the same for everyone, so sign-in and sign-up depend
// on this check.
func TestCrossOriginWritesAreRefused(t *testing.T) {
	m := testManager(t)
	admin := adminHandler(t, m)
	send := func(h http.Handler, path, token string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		for name, value := range headers {
			r.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	token := apiRequest(admin, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"same origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200},
		{"no browser headers", nil, 200},
		{"an older browser, same host", map[string]string{"Origin": "http://localhost"}, 200},
		{"another site", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"another subdomain", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"an older browser, another site", map[string]string{"Origin": "https://evil.example"}, 403},
		{"an older browser, a sandboxed page", map[string]string{"Origin": "null"}, 403},
		{"an older browser, another port", map[string]string{"Origin": "http://localhost:9999"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := send(admin, "/api/resume", token, tc.headers); w.Code != tc.want {
				t.Fatalf("%d, want %d: %s", w.Code, tc.want, w.Body)
			}
		})
	}
	// The token stays a second layer: the same origin alone isn't enough.
	sameOrigin := map[string]string{"Sec-Fetch-Site": "same-origin"}
	if w := send(admin, "/api/resume", "wrong", sameOrigin); w.Code != 403 || !strings.Contains(w.Body.String(), "verouderd") {
		t.Fatalf("a wrong token: %d %s", w.Code, w.Body)
	}
	visitor := AppHandler(m)
	public := apiRequest(visitor, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for _, path := range []string{"/api/login", "/api/signup"} {
		for name, value := range map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"} {
			if w := send(visitor, path, public, map[string]string{name: value}); w.Code != 403 || !strings.Contains(w.Body.String(), "web.cross_origin") {
				t.Errorf("%s with %s: %d %s", path, name, w.Code, w.Body)
			}
		}
	}
	// Reads stay open: a link from another site must still load the page.
	r := httptest.NewRequest("GET", "http://localhost/api/session", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	visitor.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("a read from another site: %d", w.Code)
	}
}

func TestSettingsAPIProtectsWritesAndSecrets(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	watch := "/api/watches/" + m.Store.WatchID
	read := apiRequest(h, "GET", watch, "", "", "")
	token := read.Header().Get("X-CSRF-Token")
	if token == "" {
		t.Fatal("missing CSRF token")
	}
	input := string(config.PrettyJSON(map[string]any{"config": mustView(t, m).Config, "revision": mustView(t, m).Revision}))
	for _, tc := range []struct{ name, token, origin string }{{"no token", "", ""}, {"foreign origin", token, "https://evil.example"}, {"null origin", token, "null"}, {"wrong port", token, "http://localhost:9999"}} {
		t.Run(tc.name, func(t *testing.T) {
			w := apiRequest(h, "PUT", watch, input, tc.token, tc.origin)
			if w.Code != 403 {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
	for _, method := range []string{"GET", "PUT"} {
		r := httptest.NewRequest(method, "http://attacker.example"+watch, strings.NewReader(input))
		r.Header.Set("X-CSRF-Token", token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("DNS rebinding host allowed")
		}
	}
	w := apiRequest(h, "PUT", watch, input, token, "http://localhost")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	w = apiRequest(h, "PUT", watch, input, token, "")
	if w.Code != 409 {
		t.Fatal("stale API write accepted")
	}
	for _, body := range []string{`{"config":null,"revision":2}`, `{"config":{"search":null},"revision":2}`, `{"config":{"search":{"typo":1}},"revision":2}`, `{"config":{},"revision":2,"extra":1}`} {
		w = apiRequest(h, "PUT", watch, body, token, "")
		if w.Code != 400 {
			t.Fatal(w.Code, w.Body)
		}
	}
	m.TelegramBase = newFakeBotAPI(t).URL
	w = apiRequest(h, "PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, token, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "FAKE_SECRET") {
		t.Fatal(w.Code, w.Body)
	}
	for _, path := range []string{"/api/watches", watch, watch + "/status"} {
		w = apiRequest(h, "GET", path, "", "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "FAKE_SECRET") {
			t.Fatal("token leaked", path, w.Code)
		}
	}
	w = apiRequest(h, "PUT", "/api/telegram", `{"token":""}`, token, "")
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	creds, err := m.Store.Credentials()
	if err != nil || creds.Token != "123:FAKE_SECRET" {
		t.Fatal("blank token erased connection", err)
	}
	w = apiRequest(h, "PUT", "/api/telegram", `{"token":"invalid"}`, token, "")
	if w.Code != 400 {
		t.Fatal("invalid token accepted")
	}
	// The shared chat is gone: it goes to each account's own.
	if w = apiRequest(h, "PUT", "/api/telegram", `{"token":"","chat_id":"789"}`, token, ""); w.Code != 400 {
		t.Fatal("a chat ID accepted", w.Code)
	}
	var info store.TelegramInfo
	_ = json.Unmarshal(apiRequest(h, "PUT", "/api/telegram", `{"token":""}`, token, "").Body.Bytes(), &info)
	if !info.TokenConfigured || info.Bot != "TestBot" || info.TokenState != store.TokenSaved {
		t.Fatalf("saved connection: %+v", info)
	}
}
