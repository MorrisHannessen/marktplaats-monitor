package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// accountCaller makes a normal account and returns a function that calls the app
// as that account, with the account's ID.
func accountCaller(t *testing.T, m *monitor.Manager, email string, lang i18n.Lang) (func(method, path, body string) *httptest.ResponseRecorder, string) {
	t.Helper()
	id, err := m.Store.CreateAccount(email, "long enough pw", lang)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, id)
	h := AppHandler(m)
	return func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-CSRF-Token", csrfFor(cookie))
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}, id
}

func readLink(t *testing.T, call func(method, path, body string) *httptest.ResponseRecorder) store.TelegramLink {
	t.Helper()
	w := call("GET", "/api/account/telegram", "")
	var link store.TelegramLink
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &link) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return link
}

// newFakeBotAPI is Telegram's Bot API, as far as saving a token needs it.
func newFakeBotAPI(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{"id":99,"is_bot":true,"username":"TestBot"}}`)
	}))
	t.Cleanup(server.Close)
	return server
}

// PUT /api/telegram asks Telegram first, and the routes for the shared chat are gone.
func TestSavingATokenFromTheAPI(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		io.WriteString(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	}))
	defer refused.Close()
	m.TelegramBase = refused.URL
	w := apiRequest(h, "PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, token, "")
	if _, code := errorBody(t, w); w.Code != 400 || code != "telegram.token_refused" {
		t.Fatal(w.Code, w.Body.String())
	}
	refused.Close()
	w = apiRequest(h, "PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, token, "")
	if _, code := errorBody(t, w); w.Code != 502 || code != "telegram.unreachable" {
		t.Fatal(w.Code, w.Body.String())
	}
	if creds, err := m.Store.Credentials(); err != nil || creds.Token != "" {
		t.Fatal("saved a token nobody checked", err)
	}
	m.TelegramBase = newFakeBotAPI(t).URL
	w = apiRequest(h, "PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"bot":"TestBot"`) || strings.Contains(w.Body.String(), "FAKE_SECRET") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/telegram/chats", "/api/telegram/test"} {
		if w := apiRequest(h, "POST", path, "{}", token, ""); w.Code != 405 && w.Code != 404 {
			t.Errorf("%s is still there: %d", path, w.Code)
		}
	}
}

// POST /api/telegram/check names the bot of a pasted token, saves nothing, and is
// only for admins.
func TestCheckingATokenSavesNothing(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	m.TelegramBase = newFakeBotAPI(t).URL
	w := apiRequest(h, "POST", "/api/telegram/check", `{"token":" 123:FAKE_SECRET "}`, token, "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"bot":"TestBot"}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if creds, err := m.Store.Credentials(); err != nil || creds.Token != "" {
		t.Fatal("a check saved the token", err)
	}
	for _, body := range []string{`{"token":""}`, `{"token":"invalid"}`, `{"token":"1:x","extra":1}`} {
		if w := apiRequest(h, "POST", "/api/telegram/check", body, token, ""); w.Code != 400 {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		io.WriteString(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	}))
	defer refused.Close()
	m.TelegramBase = refused.URL
	if w := apiRequest(h, "POST", "/api/telegram/check", `{"token":"123:FAKE_SECRET"}`, token, ""); w.Code != 400 {
		t.Fatal("a refused token was found", w.Code)
	} else if _, code := errorBody(t, w); code != "telegram.token_refused" {
		t.Fatal(code)
	}
	call, _ := accountCaller(t, m, "ann@example.com", i18n.NL)
	if w := call("POST", "/api/telegram/check", `{"token":"123:FAKE_SECRET"}`); w.Code != 403 {
		t.Fatal("an account that isn't admin checked a token", w.Code)
	}
}

// Every account sees its own link on the dashboard and its products, and none of
// the shared bot.
func TestViewsShowTheAccountsOwnLink(t *testing.T) {
	m := testManager(t)
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	call, id := accountCaller(t, m, "ann@example.com", i18n.NL)
	dashboard := func() monitor.DashboardView {
		t.Helper()
		w := call("GET", "/api/watches", "")
		var view monitor.DashboardView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return view
	}
	if view := dashboard(); view.Telegram != (store.TelegramInfo{}) {
		t.Fatalf("%+v", view.Telegram)
	}
	execSQL(t, m.Store, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Sam', now())`, id)
	if view := dashboard(); view.Telegram != (store.TelegramInfo{Ready: true, Chat: true}) {
		t.Fatalf("%+v", view.Telegram)
	}
	w := call("POST", "/api/track", `{"prompt":"PS5 onder €300"}`)
	var view monitor.SettingsView
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call("GET", "/api/watches/"+view.ID, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Telegram != (store.TelegramInfo{Ready: true}) {
		t.Fatal(w.Code, w.Body.String())
	}
	if views := dashboard(); len(views.Watches) != 1 || views.Watches[0].Telegram != (store.TelegramInfo{Ready: true}) || views.Watches[0].Status.LastActionError != "" {
		t.Fatalf("%+v", views.Watches)
	}
}

func TestTelegramRoutesNeedAnAccount(t *testing.T) {
	h := AppHandler(testManager(t))
	token := apiRequest(h, "GET", "/api/session", "", "", "").Header().Get("X-CSRF-Token")
	if w := apiRequest(h, "GET", "/api/account/telegram", "", token, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for _, path := range []string{"link", "unlink", "test"} {
		if w := apiRequest(h, "POST", "/api/account/telegram/"+path, "{}", token, ""); w.Code != 401 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestLinkingFromTheAPI(t *testing.T) {
	m := testManager(t)
	ctx, now := t.Context(), time.Now()
	call, _ := accountCaller(t, m, "ann@example.com", i18n.NL)
	other, _ := accountCaller(t, m, "bob@example.com", i18n.NL)

	// Without a bot there is nothing to link to.
	if link := readLink(t, call); link.State != store.TelegramNotLinked || link.Bot != "" {
		t.Fatalf("%+v", link)
	}
	if w := call("POST", "/api/account/telegram/link", "{}"); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err := m.Store.SaveTelegramToken(ctx, "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, now); err != nil {
		t.Fatal(err)
	}

	w := call("POST", "/api/account/telegram/link", "{}")
	var made struct {
		URL       string   `json:"url"`
		QR        [][]bool `json:"qr"`
		ExpiresMS int64    `json:"expires_ms"`
		TTLMS     int64    `json:"ttl_ms"`
	}
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &made) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	code, found := strings.CutPrefix(made.URL, "https://t.me/TestBot?start=")
	// 16 random bytes in base64url.
	if !found || len(code) != 22 || strings.ContainsAny(code, "+/=") {
		t.Fatal(made.URL)
	}
	// A real QR code, square, and its finder pattern in the corner.
	if len(made.QR) < 21 || len(made.QR[0]) != len(made.QR) || !made.QR[0][0] || !made.QR[0][6] || made.QR[1][1] {
		t.Fatalf("%d rows", len(made.QR))
	}
	if left := time.Until(time.UnixMilli(made.ExpiresMS)); left < 9*time.Minute || left > 10*time.Minute {
		t.Fatal(left)
	}
	if ttl := time.Duration(made.TTLMS) * time.Millisecond; ttl < 9*time.Minute || ttl > 10*time.Minute {
		t.Fatal(ttl)
	}
	if readLink(t, call).State != store.TelegramNotLinked {
		t.Fatal("linked by asking for a code")
	}

	if linked, err := m.Store.LinkTelegramChat(ctx, 0, code, 555, "Sam", now); err != nil || !linked.Linked {
		t.Fatal(linked, err)
	}
	if link := readLink(t, call); link.State != store.TelegramLinked || link.FirstName != "Sam" || link.Bot != "TestBot" {
		t.Fatalf("%+v", link)
	}
	if link := readLink(t, other); link.State != store.TelegramNotLinked || link.FirstName != "" {
		t.Fatalf("another account's link is visible: %+v", link)
	}

	if w := call("POST", "/api/account/telegram/unlink", "{}"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if readLink(t, call).State != store.TelegramNotLinked {
		t.Fatal("still linked")
	}
	// Unlinking when there's no link is fine.
	if w := call("POST", "/api/account/telegram/unlink", "{}"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLinkCodesAreLimited(t *testing.T) {
	m := testManager(t)
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	call, _ := accountCaller(t, m, "ann@example.com", i18n.NL)
	for range 20 {
		if w := call("POST", "/api/account/telegram/link", "{}"); w.Code != 201 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call("POST", "/api/account/telegram/link", "{}")
	if text, code := errorBody(t, w); w.Code != 429 || code != "telegram.link_limit" || !strings.Contains(text, "een uur") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestTelegramTestMessage(t *testing.T) {
	m := testManager(t)
	ctx, now := t.Context(), time.Now()
	var texts []string
	status := 200
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload["chat_id"] != "555" {
			t.Error("wrong chat", payload["chat_id"])
		}
		text, _ := payload["text"].(string)
		texts = append(texts, text)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == 200 {
			io.WriteString(w, `{"ok":true,"result":{}}`)
			return
		}
		io.WriteString(w, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`)
	}))
	defer server.Close()
	m.TelegramBase = server.URL
	if _, err := m.Store.SaveTelegramToken(ctx, "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, now); err != nil {
		t.Fatal(err)
	}
	call, id := accountCaller(t, m, "ann@example.com", i18n.NL)

	if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 409 {
		t.Fatal("a test without a chat", w.Code, w.Body.String())
	}
	code, _, err := m.Store.NewTelegramCode(ctx, id, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Store.LinkTelegramChat(ctx, 0, code, 555, "Sam", now); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 202 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 429 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(texts) != 3 || !strings.Contains(texts[0], "ann@example.com") {
		t.Fatal(texts)
	}

	// An hour later it works again, and a 403 means the user blocked the bot.
	execSQL(t, m.Store, `UPDATE telegram_chats SET test_window_at = now() - interval '2 hours'`)
	status = 403
	if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if readLink(t, call).State != store.TelegramBlocked {
		t.Fatal("a 403 didn't mark the chat blocked")
	}
	if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 409 {
		t.Fatal("a test to a blocked chat", w.Code, w.Body.String())
	}
}

// An unlink tells the chat, so an unlink by someone else in the account is seen.
func TestUnlinkTellsTheChat(t *testing.T) {
	m := testManager(t)
	var texts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		text, _ := payload["text"].(string)
		texts = append(texts, fmt.Sprint(payload["chat_id"])+": "+text)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer server.Close()
	m.TelegramBase = server.URL
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	call, id := accountCaller(t, m, "ann@example.com", i18n.NL)
	execSQL(t, m.Store, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Ann', now())`, id)
	if w := call("POST", "/api/account/telegram/unlink", "{}"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "555: Telegram is losgekoppeld van ann@example.com") {
		t.Fatalf("%q", texts)
	}
	// Without a chat there is nobody to tell.
	if w := call("POST", "/api/account/telegram/unlink", "{}"); w.Code != 200 || len(texts) != 1 {
		t.Fatal(w.Code, texts)
	}
}

// A test message goes out in the account's language.
func TestTelegramTestMessageUsesTheAccountsLanguage(t *testing.T) {
	m := testManager(t)
	var text string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		text, _ = payload["text"].(string)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer server.Close()
	m.TelegramBase = server.URL
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	call, id := accountCaller(t, m, "ann@example.com", i18n.EN)
	code, _, err := m.Store.NewTelegramCode(t.Context(), id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Store.LinkTelegramChat(t.Context(), 0, code, 555, "Sam", time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/account/telegram/test", "{}"); w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.HasPrefix(text, "Test alert from Marktplaats Monitor") || !strings.Contains(text, "ann@example.com") {
		t.Fatal(text)
	}
}
