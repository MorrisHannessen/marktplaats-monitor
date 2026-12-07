package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReadAPIAndAppShell(t *testing.T) {
	m := testManager(t)
	handler := adminHandler(t, m)
	watch := "/api/watches/" + m.Store.WatchID
	for _, path := range []string{"/", "/style.css", "/app.js", "/healthz", "/api/watches", watch, watch + "/status"} {
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Errorf("%s: %d", path, w.Code)
		}
		if w.Header().Get("Content-Security-Policy") == "" {
			t.Error("missing CSP")
		}
		if strings.Contains(w.Body.String(), "TELEGRAM_BOT_TOKEN") {
			t.Error("secret exposed")
		}
		if path == "/" && (!strings.Contains(w.Body.String(), `id="root"`) || !strings.Contains(w.Body.String(), `src="/app.js"`)) {
			t.Error("React mount point or local bundle is missing")
		}
		// The element symbol survives minification; function names such as
		// createRoot do not (React 19.3 no longer keeps that one).
		if path == "/app.js" && (!strings.Contains(w.Body.String(), "settings-form") || !strings.Contains(w.Body.String(), "react.transitional.element")) {
			t.Error("built React settings application is missing; build the frontend before running Go tests")
		}
	}
	for _, test := range []struct {
		method, path string
		code         int
	}{{"POST", "/api/watches", 403}, {"GET", "/.env", 404}, {"GET", "/frontend/src/App.tsx", 404}, {"GET", "/app.js.map", 404}} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(test.method, "http://localhost"+test.path, nil))
		if w.Code != test.code {
			t.Errorf("%s %s: %d", test.method, test.path, w.Code)
		}
	}
	// The single-watch routes from before multiple watches are gone.
	for _, path := range []string{"/api/settings", "/api/config", "/api/status", "/api/products"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost"+path, nil))
		if w.Code != 404 {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
}

func TestSitePagesAndNotFound(t *testing.T) {
	m := testManager(t)
	signedOut := AppHandler(m)
	send := func(h http.Handler, method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, "http://localhost"+path, nil))
		return w
	}
	shell := func(w *httptest.ResponseRecorder) bool { return strings.Contains(w.Body.String(), `id="root"`) }
	for page, lang := range map[string]string{
		"/tips-tegen-oplichting": "nl", "/contact": "nl", "/privacy": "nl", "/voorwaarden": "nl",
		"/en/scam-tips": "en", "/en/contact": "en", "/en/privacy": "en", "/en/terms": "en",
		// Password reset (#16), and the account page, a placeholder for #17.
		"/wachtwoord-vergeten": "nl", "/nieuw-wachtwoord": "nl", "/account": "nl", "/en/forgot-password": "en", "/en/new-password": "en", "/en/account": "en",
	} {
		w := send(signedOut, "GET", page)
		if w.Code != 200 || !shell(w) || !strings.Contains(w.Body.String(), `<html lang="`+lang+`">`) {
			t.Errorf("GET %s signed out: %d, shell %v:\n%s", page, w.Code, shell(w), w.Body.String())
		}
		if w := send(signedOut, "HEAD", page); w.Code != 200 {
			t.Errorf("HEAD %s: %d", page, w.Code)
		}
	}
	for path, lang := range map[string]string{"/nope": "nl", "/a/b": "nl", "/updates": "nl", "/cookies": "nl", "/en/nope": "en", "/en/privacy/x": "en"} {
		w := send(signedOut, "GET", path)
		body := w.Body.String()
		if w.Code != 404 || !shell(w) || !strings.Contains(body, `<html lang="`+lang+`">`) {
			t.Errorf("GET %s: %d, shell %v:\n%s", path, w.Code, shell(w), body)
		}
		// A page that doesn't exist has no address in another language.
		if strings.Contains(body, "canonical") || strings.Contains(body, "hreflang") {
			t.Errorf("GET %s: the 404 page links to itself:\n%s", path, body)
		}
		if w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s: the 404 page misses the usual headers", path)
		}
		if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Errorf("GET %s: Content-Type %q", path, ct)
		}
	}
	if w := send(signedOut, "HEAD", "/nope"); w.Code != 404 || w.Body.Len() != 0 {
		t.Errorf("HEAD /nope: %d with %d bytes", w.Code, w.Body.Len())
	}
	r := httptest.NewRequest("GET", "http://localhost/nope", nil)
	r.Header.Set("Accept-Language", "en-GB,en;q=0.9")
	w := httptest.NewRecorder()
	signedOut.ServeHTTP(w, r)
	if w.Code != 404 || !strings.Contains(w.Body.String(), `<html lang="en">`) {
		t.Errorf("GET /nope in English: %d:\n%s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/.env", "/app.js.map", "/index.html"} {
		if w := send(signedOut, "GET", path); w.Code != 404 || shell(w) {
			t.Errorf("GET %s: %d, shell %v", path, w.Code, shell(w))
		}
	}
	if w := send(signedOut, "GET", "/api/watches"); w.Code != 401 {
		t.Errorf("GET /api/watches signed out: %d", w.Code)
	}
	notFound := func(w *httptest.ResponseRecorder) bool {
		return w.Code == 404 && strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") && strings.Contains(w.Body.String(), `"code":"web.not_found"`)
	}
	if w := send(signedOut, "GET", "/api/nope"); !notFound(w) {
		t.Errorf("GET /api/nope signed out: %d %s", w.Code, w.Body.String())
	}
	w = send(signedOut, "GET", "/privacy/?a=1")
	if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "/privacy?a=1" {
		t.Errorf("GET /privacy/: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := send(signedOut, "GET", "/en/terms/"); w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != "/en/terms" {
		t.Errorf("GET /en/terms/: %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := send(signedOut, "GET", "/nope/"); w.Code != 404 || !shell(w) {
		t.Errorf("GET /nope/: %d", w.Code)
	}
	// Only GET and HEAD have pages: another method on an address outside the
	// API, with a valid token, is not allowed, and gets no page.
	for _, path := range []string{"/nope", "/privacy", "/api/nope"} {
		r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrfToken(r))
		w := httptest.NewRecorder()
		signedOut.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed || shell(w) {
			t.Errorf("POST %s: %d, shell %v", path, w.Code, shell(w))
		}
	}

	admin := adminHandler(t, m)
	if w := send(admin, "GET", "/nope"); w.Code != 404 || !shell(w) {
		t.Errorf("GET /nope signed in: %d, shell %v", w.Code, shell(w))
	}
	if w := send(admin, "GET", "/privacy"); w.Code != 200 || !shell(w) {
		t.Errorf("GET /privacy signed in: %d", w.Code)
	}
	if w := send(admin, "GET", "/api/nope"); !notFound(w) {
		t.Errorf("GET /api/nope signed in: %d %s", w.Code, w.Body.String())
	}
}

// Every response says no to camera, microphone and location (#115), and sets
// no Cross-Origin-Opener-Policy, which would cut an AI app off from the
// consent page it opened in a popup.
func TestBrowserPolicyHeaders(t *testing.T) {
	h := AppHandler(testManager(t))
	for _, path := range []string{"/", "/api/session", "/healthz"} {
		w := apiRequest(h, "GET", path, "", "", "")
		if got := w.Header().Get("Permissions-Policy"); !strings.Contains(got, "camera=()") || !strings.Contains(got, "geolocation=()") {
			t.Errorf("%s: Permissions-Policy %q", path, got)
		}
		if got := w.Header().Get("Cross-Origin-Opener-Policy"); got != "" {
			t.Errorf("%s: Cross-Origin-Opener-Policy %q", path, got)
		}
	}
}
