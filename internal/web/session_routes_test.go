package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats/session"
)

func TestSessionRoutes(t *testing.T) {
	h, m, admin, cookie, user := adminApp(t)
	ctx := t.Context()
	const path = "/api/account/marktplaats-session"
	var got sessionAnswer
	w, _ := as(h, cookie, "GET", path, "")
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || got.Connected || got.Session != nil || got.Live {
		t.Fatalf("without a session, off: %d %s", w.Code, w.Body)
	}
	st := session.State{Cookies: []session.Cookie{{Name: "mp_session", Value: "WEB_TEST_COOKIE_77aa"}}, UserAgent: "WebTestBrowser/2", XSRF: "WEB_TEST_XSRF_88bb"}
	if err := m.Store.ConnectSession(ctx, admin, st, time.Now()); !errors.Is(err, session.ErrOff) {
		t.Fatalf("a connect while off = %v", err)
	}
	m.Store.SessionLive = true
	if err := m.Store.ConnectSession(ctx, admin, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	w, _ = as(h, cookie, "GET", path, "")
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || !got.Live || !got.Connected || got.Session == nil || got.Session.Status != session.StatusOK {
		t.Fatalf("with a session: %d %s", w.Code, w.Body)
	}
	for _, secret := range []string{"WEB_TEST", "mp_session", "WebTestBrowser"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("the answer holds the session")
		}
	}
	// Not for a normal account, and not without the CSRF token.
	userCookie := sessionFor(t, m.Store, user)
	for _, method := range []string{"GET", "DELETE"} {
		if w, _ := as(h, userCookie, method, path, ""); w.Code != http.StatusForbidden {
			t.Errorf("%s by a normal account: %d", method, w.Code)
		}
	}
	r := httptest.NewRequest("DELETE", "http://localhost"+path, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code < 400 {
		t.Errorf("DELETE without a CSRF token: %d", rec.Code)
	}
	if _, ok, _ := m.Store.SessionView(ctx, admin); !ok {
		t.Fatal("a refused DELETE disconnected the session")
	}
	w, _ = as(h, cookie, "DELETE", path, "")
	if w.Code != 200 {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	if _, ok, _ := m.Store.SessionView(ctx, admin); ok {
		t.Error("DELETE kept the session")
	}
}
