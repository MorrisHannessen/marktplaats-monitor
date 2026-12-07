package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
)

func TestSellerDraftSettingsArchiveAndCSRF(t *testing.T) {
	m := testManager(t)
	fleet := monitor.NewFleet(m)
	cfg := mustView(t, m).Config
	cfg.Messaging.Mode = "drafts"
	view, err := m.Update(cfg, mustView(t, m).Revision)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustRecord(t, m.Store, nil, cfg, now)
	mustRecord(t, m.Store, []marktplaats.Product{sample("m1", 20000)}, cfg, now.Add(time.Second))
	cfg.Messaging.Template = "Is {title} beschikbaar?"
	view, err = m.Update(cfg, view.Revision)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := m.Store.SellerMessages(context.Background(), "", "")
	if len(items) != 1 || items[0].State != "cancelled" {
		t.Fatal("saved edits did not cancel draft")
	}
	mustRecord(t, m.Store, []marktplaats.Product{sample("m2", 20000)}, cfg, now.Add(2*time.Second))
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	if got := apiRequest(h, "POST", "/api/messages/pause", `{"paused":true}`, "", ""); got.Code != 403 {
		t.Fatal("missing CSRF accepted")
	}
	if got := apiRequest(h, "POST", "/api/messages/pause", `{"paused":true}`, token, ""); got.Code != 200 {
		t.Fatal(got.Body.String())
	}
	if err = fleet.Archive(view.ID, view.Revision); err != nil {
		t.Fatal(err)
	}
	items, _ = m.Store.SellerMessages(context.Background(), "", "")
	for _, item := range items {
		if item.State != "cancelled" {
			t.Fatal("archive left a draft")
		}
	}
}

func TestOAuthEncryptedConnectionReplayRefreshAndDisconnect(t *testing.T) {
	t.Setenv("MARKTPLAATS_CLIENT_ID", "test-client")
	t.Setenv("MARKTPLAATS_CLIENT_SECRET", "test-secret")
	t.Setenv("MARKTPLAATS_REDIRECT_URI", "http://localhost/api/marktplaats/callback")
	s := testStore(t)
	a := newAccountOAuth(s)
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/accounts/oauth/token":
			calls++
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("client_secret") != "test-secret" {
				t.Error("missing client secret")
			}
			if calls > 1 && r.Form.Get("refresh_token") != "secret-refresh" {
				t.Error("refresh token missing")
			}
			writeJSON(w, accountTokens{Access: "secret-access", Refresh: "secret-refresh", Type: "bearer", Expires: 3600})
		case "/v2/me":
			if r.Header.Get("Authorization") != "Bearer secret-access" {
				t.Error("missing user authorization")
			}
			w.Header().Set("Location", "/v2/users/123")
			w.WriteHeader(302)
		case "/v2/users/123":
			writeJSON(w, map[string]any{"userId": 123, "name": "Test account"})
		default:
			t.Error("unexpected upstream request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	a.authBase = upstream.URL
	a.apiBase = upstream.URL
	rt := newRoutes()
	registerOAuthRoutes(rt, a)
	mux := rt.mux
	start := apiRequest(mux, "POST", "/api/marktplaats/connect", "{}", "", "")
	if start.Code != 200 {
		t.Fatal(start.Body.String())
	}
	var link struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &link); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link.URL)
	callback := "http://localhost/api/marktplaats/callback?code=test-code&state=" + u.Query().Get("state")
	missing := httptest.NewRecorder()
	mux.ServeHTTP(missing, httptest.NewRequest("GET", callback, nil))
	if missing.Code != 400 || calls != 0 {
		t.Fatal("unbound callback accepted")
	}
	req := httptest.NewRequest("GET", callback, nil)
	req.AddCookie(start.Result().Cookies()[0])
	done := httptest.NewRecorder()
	mux.ServeHTTP(done, req)
	if done.Code != 303 {
		t.Fatal(done.Body.String())
	}
	var stored []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT secret FROM marktplaats_account`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "secret-") {
		t.Fatal("plaintext token persisted")
	}
	tokens, err := a.unseal(stored)
	if err != nil || tokens.Access != "secret-access" {
		t.Fatal("encrypted token roundtrip", err)
	}
	public := apiRequest(mux, "GET", "/api/marktplaats/account", "", "", "")
	if strings.Contains(public.Body.String(), "secret-") || !strings.Contains(public.Body.String(), "Test account") {
		t.Fatal("account response", public.Body.String())
	}
	replay := httptest.NewRecorder()
	mux.ServeHTTP(replay, req)
	if replay.Code != 400 || calls != 1 {
		t.Fatal("callback replay accepted")
	}
	execSQL(t, s, `UPDATE marktplaats_account SET expires_at = 'epoch'`)
	refresh := apiRequest(mux, "POST", "/api/marktplaats/refresh", "{}", "", "")
	if refresh.Code != 200 || calls != 2 {
		t.Fatal("refresh failed", refresh.Body.String())
	}
	disconnected := apiRequest(mux, "POST", "/api/marktplaats/disconnect", "{}", "", "")
	if disconnected.Code != 200 {
		t.Fatal(disconnected.Body.String())
	}
	var n int
	s.DB.QueryRow(t.Context(), `SELECT count(*) FROM marktplaats_account`).Scan(&n)
	if n != 0 {
		t.Fatal("disconnect retained tokens")
	}
}
func TestOAuthRejectsTokenExfiltrationRedirect(t *testing.T) {
	a := newAccountOAuth(testStore(t))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://example.com/v2/users/1")
		w.WriteHeader(302)
	}))
	defer upstream.Close()
	a.apiBase = upstream.URL
	if _, _, err := a.identity(context.Background(), "secret"); err == nil {
		t.Fatal("cross-host account redirect accepted")
	}
}
