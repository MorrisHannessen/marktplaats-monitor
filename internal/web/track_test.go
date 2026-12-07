package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
)

func TestTrackPrompt(t *testing.T) {
	for _, tc := range []struct {
		prompt, query string
		cents         int64
	}{
		{"Mac mini M4 under €400", "Mac mini M4", 40000},
		// The example in trackPrompt's own error message.
		{"Mac mini M4 onder €400", "Mac mini M4", 40000},
		{"I want a PS5 for cheap", "PS5", 0},
		{"find me an iPhone 15 Pro for under 650 euro", "iPhone 15 Pro", 65000},
		{"ik zoek een goedkope Nintendo Switch tot €150,50", "Nintendo Switch", 15050},
		{"  Sony WH-1000XM5 max 200€ ", "Sony WH-1000XM5", 20000},
	} {
		query, price, err := trackPrompt(tc.prompt)
		got := int64(0)
		if price != nil {
			got = int64(*price)
		}
		if err != nil || query != tc.query || got != tc.cents {
			t.Errorf("%q: got %q %d %v", tc.prompt, query, got, err)
		}
	}
	if _, _, err := trackPrompt("under €300"); err == nil {
		t.Fatal("accepted a prompt without a product")
	}
	// The limit is 100 characters, as the error says, not 100 bytes: "é" is
	// two bytes in UTF-8.
	if _, _, err := trackPrompt(strings.Repeat("é", 100)); err != nil {
		t.Errorf("rejected a product name of exactly 100 characters: %v", err)
	}
	if _, _, err := trackPrompt(strings.Repeat("é", 101)); err == nil {
		t.Error("accepted a product name of 101 characters")
	}
}

func TestAccountsOnlySeeTheirOwnWatches(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	signup := func(email string) string {
		t.Helper()
		b := newBrowser(h, "")
		w := signUp(t, m, b, email, "long enough pw")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"`+email+`"`) || !strings.Contains(w.Body.String(), `"role":"user"`) {
			t.Fatal(w.Code, w.Body.String())
		}
		cookie := b.cookies[sessionCookie]
		if w.Header().Get("X-CSRF-Token") != csrfFor(cookie) {
			t.Fatal("sign-up did not hand out the session's CSRF token")
		}
		return cookie
	}
	call := func(method, path, body, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		// The token the sign-up response gave this session.
		r.Header.Set("X-CSRF-Token", csrfFor(cookie))
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	ann, bob := signup("ann@example.com"), signup("bob@example.com")
	// A taken address gets the same answer as a new one, and no account (#18).
	if w := apiRequest(h, "POST", "/api/signup", `{"email":"ANN@example.com","password":"long enough pw"}`, token, ""); w.Code != 202 || usersWith(t, m, "ann@example.com") != 1 {
		t.Fatal("duplicate email", w.Code)
	}
	if w := apiRequest(h, "POST", "/api/signup", `{"email":"cy@example.com","password":"short"}`, token, ""); w.Code != 400 {
		t.Fatal("short password accepted", w.Code)
	}
	tracked := call("POST", "/api/track", `{"prompt":"Mac mini M4 under €400"}`, ann)
	var view monitor.SettingsView
	if tracked.Code != 201 || json.Unmarshal(tracked.Body.Bytes(), &view) != nil || view.Config.Search.Query != "Mac mini M4" || !view.Config.Monitor.Enabled || view.Config.Notifications.MaxPrice == nil || *view.Config.Notifications.MaxPrice != 40000 {
		t.Fatal(tracked.Code, tracked.Body.String())
	}
	var dash monitor.DashboardView
	if w := call("GET", "/api/watches", "", ann); json.Unmarshal(w.Body.Bytes(), &dash) != nil || len(dash.Watches) != 1 || dash.Watches[0].ID != view.ID {
		t.Fatal(w.Body.String())
	}
	if w := call("GET", "/api/watches", "", bob); json.Unmarshal(w.Body.Bytes(), &dash) != nil || len(dash.Watches) != 0 {
		t.Fatal("another account's watch is visible", w.Body.String())
	}
	for _, path := range []string{"/api/watches/" + view.ID, "/api/watches/" + view.ID + "/deals", "/api/watches/" + view.ID + "/history"} {
		if w := call("GET", path, "", bob); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
	if w := call("POST", "/api/watches/"+view.ID+"/archive", `{"revision":`+jsonInt(view.Revision)+`}`, bob); w.Code != 404 {
		t.Fatal("archived another account's watch", w.Code)
	}
	// Shared connections stay with the admins.
	for _, path := range []string{"/api/ai", "/api/marktplaats/account", "/api/messages"} {
		if w := call("GET", path, "", ann); w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
	cfg := view.Config
	cfg.Notifications.Enabled = true
	body, _ := json.Marshal(map[string]any{"config": cfg, "revision": view.Revision})
	if w := call("PUT", "/api/watches/"+view.ID, string(body), ann); w.Code != 400 || !strings.Contains(w.Body.String(), "Telegram") {
		t.Fatal("account turned alerts on without a chat", w.Code, w.Body.String())
	}
	// Accounts sign in with their email; an admin's watches stay separate too.
	login := apiRequest(h, "POST", "/api/login", `{"username":"ann@example.com","password":"long enough pw"}`, token, "")
	if login.Code != 200 || !strings.Contains(login.Body.String(), `"email":"ann@example.com"`) {
		t.Fatal(login.Code, login.Body.String())
	}
	admin := sessionFor(t, m.Store, testAdmin(t, m.Store).ID)
	if w := call("GET", "/api/watches", "", admin); json.Unmarshal(w.Body.Bytes(), &dash) != nil || len(dash.Watches) != 1 || dash.Watches[0].ID == view.ID {
		t.Fatal("admin dashboard changed", w.Body.String())
	}
}

// What someone types with a price gets alerts when the account has a chat for
// them, whatever its role. Without a chat or a price it's tracked all the same.
func TestTrackTurnsAlertsOnForALinkedAccount(t *testing.T) {
	m := testManager(t)
	call, id := accountCaller(t, m, "ann@example.com", i18n.NL)
	// A normal account follows one product: each one replaces the last (#15).
	var last *monitor.SettingsView
	track := func(prompt string) monitor.SettingsView {
		t.Helper()
		replace := ""
		if last != nil {
			replace = fmt.Sprintf(`,"replace":{"id":%q,"revision":%d}`, last.ID, last.Revision)
		}
		w := call("POST", "/api/track", `{"prompt":"`+prompt+`"`+replace+`}`)
		var view monitor.SettingsView
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		last = &view
		return view
	}
	if view := track("Mac mini M4 onder €400"); view.Config.Notifications.Enabled || view.Telegram.Ready {
		t.Fatalf("alerts on without a chat: %+v", view.Telegram)
	}
	execSQL(t, m.Store, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Sam', now())`, id)
	if view := track("PS5 Slim onder €300"); !view.Config.Notifications.Enabled || !view.Telegram.Ready {
		t.Fatalf("no alerts for a linked account: %+v", view.Telegram)
	}
	if view := track("Fiets"); view.Config.Notifications.Enabled {
		t.Fatal("alerts on without a price")
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }
