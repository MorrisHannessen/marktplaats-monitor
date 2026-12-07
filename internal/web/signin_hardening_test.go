package web

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Signing in again ends the session this browser had (#113).
func TestSigningInEndsTheBrowsersSession(t *testing.T) {
	h, m, user := resetApp(t)
	old := sessionFor(t, m.Store, user)
	w, next := as(h, old, "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`)
	if w.Code != 200 || next == "" || next == old {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body)
	}
	if signedInAs(t, h, old) || !signedInAs(t, h, next) {
		t.Fatal("the browser's old session still works, or the new one doesn't")
	}
	// Another account's session in this browser ends too.
	other, err := m.Store.CreateAccount("ander@voorbeeld.nl", "other password 1", "nl")
	if err != nil {
		t.Fatal(err)
	}
	theirs := sessionFor(t, m.Store, other)
	if w, _ := as(h, theirs, "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`); w.Code != 200 || signedInAs(t, h, theirs) {
		t.Fatalf("another account's session in this browser: %d %s", w.Code, w.Body)
	}
}

// A browser's Origin must be the whole origin the request came to: another
// port on the same host is another site, for every method (#113). A browser's
// Sec-Fetch-Site decides first. Agents send neither header.
func TestAgentRoutesCheckTheWholeOrigin(t *testing.T) {
	// APP_URL is https://monitor.example, on a host of APP_HOSTS,
	// behind a proxy that hands the app another Host.
	m := testManager(t) // clears APP_HOSTS
	t.Setenv("APP_HOSTS", "monitor.example")
	t.Setenv("APP_URL", "https://monitor.example")
	h := AppHandler(m)
	body := `{"email":"a@voorbeeld.nl","accepted_terms":false}`
	for name, c := range map[string]struct {
		method, origin, site string
		refused              bool
	}{
		"another port":                 {"POST", "http://localhost:9999", "", true},
		"no port":                      {"POST", "http://localhost", "", true},
		"https next to http":           {"POST", "https://localhost:8080", "", true},
		"the same":                     {"POST", "http://localhost:8080", "", false},
		"APP_URL":                      {"POST", "https://monitor.example", "", false},
		"no origin":                    {"POST", "", "", false},
		"same-origin says the browser": {"POST", "http://127.0.0.1:8080", "same-origin", false},
		"cross-site says the browser":  {"POST", "http://localhost:8080", "cross-site", true},
		"same-site says the browser":   {"POST", "http://localhost:8080", "same-site", true},
		"a GET from another port":      {"GET", "http://localhost:9999", "", true},
	} {
		for _, path := range []string{"/agent/sign-up", "/mcp"} {
			r := httptest.NewRequest(c.method, "http://localhost:8080"+path, strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if c.site != "" {
				r.Header.Set("Sec-Fetch-Site", c.site)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			cross := w.Code == 403 && strings.Contains(w.Body.String(), "web.cross_origin")
			if cross != c.refused {
				t.Errorf("%s %s: %d %s", name, path, w.Code, w.Body)
			}
		}
	}
}

// After RestoreWindow the right password learns the account can't be restored
// any more, and a restore is refused (#113).
func TestRestoreRefusedAfterTheWindow(t *testing.T) {
	h, m, user := resetApp(t)
	execSQL(t, m.Store, `UPDATE users SET deleted_at = $2 WHERE id = $1`, user, time.Now().Add(-31*24*time.Hour))
	w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`)
	if w.Code != 409 || codeOf(w) != "account.deleted" || !strings.Contains(w.Body.String(), `"restorable":false`) {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body)
	}
	w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123","restore":true}`)
	if w.Code != 409 || codeOf(w) != "account.restore_expired" || session != "" {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	execSQL(t, m.Store, `UPDATE users SET deleted_at = now() WHERE id = $1`, user)
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`); !strings.Contains(w.Body.String(), `"restorable":true`) {
		t.Fatalf("within the window: %d %s", w.Code, w.Body)
	}
}
