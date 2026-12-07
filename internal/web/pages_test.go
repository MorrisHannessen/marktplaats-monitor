package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

func TestPagesInBothLanguages(t *testing.T) {
	h := AppHandler(testManager(t))
	get := func(path, acceptLanguage, cookie string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost"+path, nil)
		if acceptLanguage != "" {
			r.Header.Set("Accept-Language", acceptLanguage)
		}
		if cookie != "" {
			r.Header.Set("Cookie", "lang="+cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Dutch at the root, English under /en/, each with links to both.
	for path, want := range map[string]string{"/": "nl", "/starten": "nl", "/en/": "en", "/en/start": "en", "/en/sign-up": "en", "/en/log-in": "en", "/en/connect": "en"} {
		w := get(path, "", "")
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `<html lang="`+want+`">`) {
			t.Errorf("%s: got %d, want lang %s:\n%s", path, w.Code, want, body)
		}
		if !strings.Contains(body, `hreflang="nl"`) || !strings.Contains(body, `hreflang="en"`) || !strings.Contains(body, `hreflang="x-default"`) || !strings.Contains(body, `<link rel="canonical" href="http://localhost`+path+`">`) {
			t.Errorf("%s: missing hreflang or canonical:\n%s", path, body)
		}
	}
	if body := get("/en/start", "", "").Body.String(); !strings.Contains(body, `hreflang="nl" href="http://localhost/starten"`) || !strings.Contains(body, "Loading Marktplaats Monitor…") {
		t.Errorf("/en/start: wrong counterpart or text:\n%s", body)
	}
	if body := get("/inloggen", "", "").Body.String(); !strings.Contains(body, `hreflang="en" href="http://localhost/en/log-in"`) || !strings.Contains(body, "Marktplaats Monitor laden…") {
		t.Errorf("/inloggen: wrong counterpart or text:\n%s", body)
	}

	// A Dutch page sends a visitor who asks for English to the English page,
	// with the query string; the cookie beats the browser.
	for _, tc := range []struct{ path, accept, cookie, to string }{
		{"/", "en-GB,en;q=0.9", "", "/en/"},
		{"/starten?zoek=PS5", "en", "", "/en/start?zoek=PS5"},
		{"/koppelen", "nl", "en", "/en/connect"},
		{"/", "en", "nl", ""},
		{"/", "de-DE", "", ""},
		{"/en/start", "nl", "nl", ""},
	} {
		w := get(tc.path, tc.accept, tc.cookie)
		if tc.to == "" {
			if w.Code != 200 {
				t.Errorf("%s (%q, cookie %q): got %d, want 200", tc.path, tc.accept, tc.cookie, w.Code)
			}
			continue
		}
		if w.Code != 302 || w.Header().Get("Location") != tc.to {
			t.Errorf("%s (%q, cookie %q): got %d to %q, want 302 to %q", tc.path, tc.accept, tc.cookie, w.Code, w.Header().Get("Location"), tc.to)
		}
		if !strings.Contains(w.Header().Get("Vary"), "Accept-Language") {
			t.Errorf("%s: no Vary: Accept-Language", tc.path)
		}
	}
	if w := get("/en", "", ""); w.Code != 301 || w.Header().Get("Location") != "/en/" {
		t.Errorf("/en: got %d to %q", w.Code, w.Header().Get("Location"))
	}
	if w := get("/en/nope", "", ""); w.Code != 404 {
		t.Errorf("/en/nope: got %d", w.Code)
	}
}

// A new account gets the language of the page it signed up on.
func TestSignUpKeepsThePagesLanguage(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	for lang, email := range map[string]string{"nl": "nederlands@example.com", "en": "english@example.com"} {
		got := signUp(t, m, newBrowser(h, lang), email, "long enough password")
		if got.Code != 200 {
			t.Fatalf("%s: %d %s", lang, got.Code, got.Body)
		}
		var v struct {
			Account struct{ Language string } `json:"account"`
		}
		if err := json.Unmarshal(got.Body.Bytes(), &v); err != nil || v.Account.Language != lang {
			t.Errorf("%s: account language %q (%v)", lang, v.Account.Language, err)
		}
	}
}

func TestErrorsComeInTheRequestsLanguage(t *testing.T) {
	h := adminHandler(t, testManager(t))
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for lang, want := range map[string]string{"nl": "Typ het product", "en": "Type the product"} {
		r := httptest.NewRequest("POST", "http://localhost/api/track", strings.NewReader(`{"prompt":"onder €300"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", token)
		r.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var body struct{ Error, Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != 400 || body.Code != "track.empty" || !strings.HasPrefix(body.Error, want) {
			t.Errorf("%s: got %d %+v", lang, w.Code, body)
		}
	}
}

func TestTheAccountKeepsItsLanguage(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	session := func() string {
		var v struct {
			Account struct{ Language string } `json:"account"`
		}
		_ = json.Unmarshal(apiRequest(h, "GET", "/api/session", "", "", "").Body.Bytes(), &v)
		return v.Account.Language
	}
	if got := session(); got != "nl" {
		t.Fatalf("new account: language %q, want nl", got)
	}
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	// Without a header, as from MCP or a script: the account's language.
	notFound := func(accept string) string {
		t.Helper()
		r := httptest.NewRequest("GET", "http://localhost/api/watches/0192f3a4-0000-7000-8000-000000000001", nil)
		if accept != "" {
			r.Header.Set("Accept-Language", accept)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var body struct{ Error string }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 404 {
			t.Fatalf("got %d %s: %v", w.Code, w.Body, err)
		}
		return body.Error
	}
	if got := notFound(""); !strings.HasPrefix(got, "Dit product") {
		t.Errorf("Dutch account, no header: %q", got)
	}
	if w := apiRequest(h, "PUT", "/api/account/language", `{"language":"en"}`, token, ""); w.Code != 200 {
		t.Fatalf("PUT en: got %d %s", w.Code, w.Body)
	}
	if got := session(); got != "en" {
		t.Errorf("after PUT en: language %q", got)
	}
	if got := notFound(""); !strings.HasPrefix(got, "Product not found") {
		t.Errorf("English account, no header: %q", got)
	}
	if got := notFound("nl"); !strings.HasPrefix(got, "Dit product") {
		t.Errorf("English account on a Dutch page: %q", got)
	}
	var language string
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT language FROM users WHERE id = $1`, testAdmin(t, m.Store).ID).Scan(&language); err != nil || language != "en" {
		t.Errorf("saved language %q: %v", language, err)
	}
	if lang, err := m.Store.WatchLanguage(t.Context()); err != nil || lang != i18n.EN {
		t.Errorf("the alerts of the account's watch: %q %v", lang, err)
	}
	if w := apiRequest(h, "PUT", "/api/account/language", `{"language":"de"}`, token, ""); w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"web.language_invalid"`) {
		t.Errorf("PUT de: got %d %s", w.Code, w.Body)
	}
}
