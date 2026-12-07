package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// requestIn sends a request as the app does from a page in lang.
func requestIn(h http.Handler, lang, method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", token)
	r.Header.Set("Accept-Language", lang)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func errorBody(t *testing.T, w *httptest.ResponseRecorder) (text, code string) {
	t.Helper()
	var body struct{ Error, Code string }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return body.Error, body.Code
}

// An error comes back in the language of the page that asked, with the same
// code in both.
func TestSignInErrorsComeInTheRequestsLanguage(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	for lang, want := range map[string]string{
		"nl-NL,nl;q=0.9": "Dit e-mailadres of wachtwoord klopt niet.",
		"en-GB,en;q=0.9": "Incorrect email or password.",
	} {
		got := requestIn(h, lang, "POST", "/api/login", `{"username":"karsten","password":"wrong password!!"}`, token)
		if text, code := errorBody(t, got); got.Code != 401 || text != want || code != "web.signin_incorrect" {
			t.Errorf("%s: %d %q (code %q), want %q", lang, got.Code, text, code, want)
		}
	}
}

func TestSettingsErrorsComeInTheRequestsLanguage(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	cfg := mustView(t, m).Config
	cfg.Search.Postcode = "Utrecht"
	input := string(config.PrettyJSON(map[string]any{"config": cfg, "revision": mustView(t, m).Revision}))
	for lang, want := range map[string]string{
		"nl": "Vul een geldige Nederlandse postcode in, zoals 1011AB.",
		"en": "Enter a valid Dutch postcode, such as 1011AB.",
	} {
		got := requestIn(h, lang, "PUT", "/api/watches/"+m.Store.WatchID, input, token)
		if text, code := errorBody(t, got); got.Code != 400 || text != want || code != "config.postcode_invalid" {
			t.Errorf("%s: %d %q (code %q), want %q", lang, got.Code, text, code, want)
		}
	}
}

// Why the scrapers stopped is kept once and shown in each reader's language.
func TestStopReasonComesInTheRequestsLanguage(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	reason := store.NoteOf(i18n.E("marktplaats.http_stopped", 403))
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat, blocked_reason) VALUES ('scraper-1', now(), $1)`, reason)
	for lang, want := range map[string]string{
		"nl": "HTTP 403; verzoek gestopt, niets omzeild",
		"en": "HTTP 403; request stopped, no bypass attempted",
	} {
		got := requestIn(h, lang, "GET", "/api/watches", "", "")
		var view struct {
			Shared struct {
				BlockedReason string `json:"blocked_reason"`
			}
			Watches []struct {
				Status struct {
					BlockedReason string `json:"blocked_reason"`
				}
			}
		}
		if err := json.Unmarshal(got.Body.Bytes(), &view); err != nil || len(view.Watches) != 1 {
			t.Fatalf("%s: %s %v", lang, got.Body, err)
		}
		if view.Shared.BlockedReason != want || view.Watches[0].Status.BlockedReason != want {
			t.Errorf("%s: %+v, want %q", lang, view, want)
		}
		// Check now says why it can't, in the same language.
		check := requestIn(h, lang, "POST", "/api/watches/"+m.Store.WatchID+"/check", `{}`, got.Header().Get("X-CSRF-Token"))
		if text, code := errorBody(t, check); check.Code != 409 || !strings.HasSuffix(text, ": "+want) || code != "watch.stopped" {
			t.Errorf("%s: check now: %d %q (code %q)", lang, check.Code, text, code)
		}
	}
}
