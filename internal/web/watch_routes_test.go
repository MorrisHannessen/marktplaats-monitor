package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

func testFleet(t *testing.T) *monitor.Fleet {
	t.Helper()
	return monitor.NewFleet(testManager(t))
}
func addWatch(t *testing.T, f *monitor.Fleet, query string) *monitor.Manager {
	t.Helper()
	cfg := manualTestConfig()
	cfg.Search.Query = query
	v, err := f.CreateFor(cfg, testAdmin(t, f.Primary.Store), nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.Lookup(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
func TestMultiWatchAPIAndSharedTelegram(t *testing.T) {
	f := testFleet(t)
	h := adminHandler(t, f.Primary)
	read := apiRequest(h, "GET", "/api/watches", "", "", "")
	token := read.Header().Get("X-CSRF-Token")
	if token == "" || read.Code != 200 {
		t.Fatal(read.Code)
	}
	cfg := manualTestConfig()
	cfg.Search.Query = "steam deck"
	body := string(config.PrettyJSON(map[string]any{"config": cfg}))
	if w := apiRequest(h, "POST", "/api/watches", body, "", ""); w.Code != 403 {
		t.Fatal("unprotected creation")
	}
	w := apiRequest(h, "POST", "/api/watches", body, token, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	var created monitor.SettingsView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == f.Primary.Store.WatchID || created.Config.Monitor.Enabled {
		t.Fatal("create not independent and paused")
	}
	m, err := f.Lookup(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Primary.Store.SaveTelegramToken(t.Context(), "123:FAKE_SHARED_TOKEN", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	created.Config.Notifications.Enabled = true
	if _, err = m.Update(created.Config, created.Revision); !errors.Is(err, store.ErrNoTelegramChat) {
		t.Fatal("alerts on without a chat", err)
	}
	execSQL(t, f.Primary.Store, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 456, 'Sam', now())`, testAdmin(t, f.Primary.Store).ID)
	if !mustView(t, m).Telegram.Ready {
		t.Fatal("the account's link doesn't show on its product")
	}
	if _, err = m.Update(created.Config, created.Revision); err != nil {
		t.Fatal(err)
	}
	view, err := f.DashboardFor(testAdmin(t, f.Primary.Store))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "FAKE_SHARED_TOKEN") {
		t.Fatal("secret leaked")
	}
	if w = apiRequest(h, "PUT", "/api/watches/unknown", body, token, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	cfg.Monitor.Enabled = true
	if w = apiRequest(h, "POST", "/api/watches", string(config.PrettyJSON(map[string]any{"config": cfg})), token, ""); w.Code != 400 {
		t.Fatal("new watch started without explicit start")
	}
}

// Postgres accepts other spellings of a UUID; the routes must not.
func TestWatchRoutesRejectOtherUUIDSpellings(t *testing.T) {
	f := testFleet(t)
	b := addWatch(t, f, "bicycle")
	view := mustView(t, b)
	if err := f.Archive(view.ID, view.Revision); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(t, f.Primary)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	body := fmt.Sprintf(`{"revision":%d}`, view.Revision+1)
	if w := apiRequest(h, "POST", "/api/watches/"+strings.ToUpper(view.ID)+"/restore", body, token, ""); w.Code != 404 {
		t.Fatalf("restore by another spelling: %d %s", w.Code, w.Body.String())
	}
	if w := apiRequest(h, "POST", "/api/watches/"+view.ID+"/restore", body, token, ""); w.Code != 200 {
		t.Fatalf("restore: %d %s", w.Code, w.Body.String())
	}
}

// A normal account at its limit gets 409 with the product it follows, and the
// same request with replace swaps (#15). The dashboard says the limit.
func TestOneProductAndTheSwapOverHTTP(t *testing.T) {
	m := testManager(t)
	h := AppHandler(m)
	user, err := m.Store.CreateAccount("een@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	w, _ := as(h, cookie, "POST", "/api/track", `{"prompt":"PS5 Slim onder 300 euro"}`)
	if w.Code != 201 {
		t.Fatalf("the first product: %d %s", w.Code, w.Body)
	}
	var first monitor.SettingsView
	_ = json.Unmarshal(w.Body.Bytes(), &first)
	w, _ = as(h, cookie, "POST", "/api/track", `{"prompt":"iPhone 15 Pro onder 650 euro"}`)
	var limit struct {
		Code    string
		Limit   int
		Current struct {
			ID       string
			Query    string
			Revision int64
		}
	}
	_ = json.Unmarshal(w.Body.Bytes(), &limit)
	if w.Code != 409 || limit.Code != "watch.account_limit" || limit.Limit != 1 || limit.Current.ID != first.ID || limit.Current.Query != "PS5 Slim" || limit.Current.Revision != first.Revision {
		t.Fatalf("a second product: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "één product tegelijk") {
		t.Fatalf("the limit's text: %s", w.Body)
	}
	replace := fmt.Sprintf(`"replace":{"id":%q,"revision":%d}`, first.ID, first.Revision)
	if w, _ = as(h, cookie, "POST", "/api/track", `{"prompt":"iPhone 15 Pro onder 650 euro",`+replace+`}`); w.Code != 201 || !strings.Contains(w.Body.String(), `"query":"iPhone 15 Pro"`) {
		t.Fatalf("swap: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "GET", "/api/watches", "")
	if !strings.Contains(w.Body.String(), `"limit":1`) || strings.Contains(w.Body.String(), `"PS5 Slim"`) {
		t.Fatalf("dashboard after the swap: %s", w.Body)
	}
	// Restoring the first without replace is past the limit too.
	if w, _ = as(h, cookie, "POST", "/api/watches/"+first.ID+"/restore", fmt.Sprintf(`{"revision":%d}`, first.Revision+1)); w.Code != 409 || !strings.Contains(w.Body.String(), `"current":{`) {
		t.Fatalf("restore past the limit: %d %s", w.Code, w.Body)
	}
}
