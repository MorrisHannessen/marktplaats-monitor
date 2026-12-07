package web

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/secrets"
	"marktplaats-monitor/internal/store"
)

// What another server sealed doesn't open here: the pages say so, the app keeps
// working, and no route shows a secret.
func TestRoutesSayWhatTheServerCantRead(t *testing.T) {
	t.Setenv("MARKTPLAATS_CLIENT_ID", "test-client")
	t.Setenv("MARKTPLAATS_CLIENT_SECRET", "test-secret")
	t.Setenv("MARKTPLAATS_REDIRECT_URI", "http://localhost/api/marktplaats/callback")
	m := testManager(t)
	s := m.Store
	other, err := secrets.New(bytes.Repeat([]byte("o"), 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := *s
	elsewhere.Keys = other
	if _, err := elsewhere.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := elsewhere.SaveAIKey(t.Context(), "sk-proj-FAKE_SECRET_abcdef1234", time.Now()); err != nil {
		t.Fatal(err)
	}
	// As the code before the app key left it.
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO marktplaats_account (account_id, name, secret, expires_at) VALUES ('1', 'n', $1, now())`, []byte("an old value")); err != nil {
		t.Fatal(err)
	}
	m.Judge = scam.NewAPIJudge(s, ai.Config{Prices: map[string]ai.Price{scam.DefaultScamModel: {InputPerM: 0.1, OutputPerM: 0.5}}, ScamBudget: 1_000_000}, "")
	h := adminHandler(t, m)

	get := func(path string, out any) {
		t.Helper()
		w := apiRequest(h, "GET", path, "", "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "FAKE_SECRET") || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	var fleet struct {
		Telegram store.TelegramInfo `json:"telegram"`
	}
	get("/api/watches", &fleet)
	if fleet.Telegram.TokenState != store.TokenUnreadable || fleet.Telegram.TokenConfigured {
		t.Fatalf("telegram: %+v", fleet.Telegram)
	}
	var key AIStatus
	get("/api/ai", &key)
	if key.Key != store.AIKeyUnreadable || key.KeyHint != "1234" {
		t.Fatalf("AI key: %+v", key)
	}
	var account struct {
		Status    string `json:"status"`
		Connected bool   `json:"connected"`
	}
	get("/api/marktplaats/account", &account)
	if account.Status != "reconnect_required" || account.Connected {
		t.Fatalf("marktplaats: %+v", account)
	}

	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")

	// Pasting the token and the key again repairs them, with this server's key.
	m.TelegramBase = newFakeBotAPI(t).URL
	var info store.TelegramInfo
	w := apiRequest(h, "PUT", "/api/telegram", `{"token":"123:FAKE_SECRET"}`, token, "")
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.TokenState != store.TokenSaved {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := s.SaveAIKey(t.Context(), "sk-proj-FAKE_SECRET_abcdef5678", time.Now()); err != nil {
		t.Fatal(err)
	}
	key = AIStatus{}
	get("/api/ai", &key)
	if key.Key != store.AIKeySaved || key.KeyHint != "5678" {
		t.Fatalf("AI key after pasting: %+v", key)
	}
}

// The bot's name can outlive its token. Nobody reads what people send the bot then,
// so no link can finish: not a new one, and not from a blocked chat.
func TestNoLinkWithoutAToken(t *testing.T) {
	m := testManager(t)
	s := m.Store
	admin := testAdmin(t, s)
	if _, err := s.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.Queries.SaveTelegramChat(t.Context(), db.SaveTelegramChatParams{UserID: admin.ID, ChatID: 555, FirstName: "Sam", LinkedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := s.BlockTelegramChat(t.Context(), 0, 555, time.Now()); err != nil {
		t.Fatal(err)
	}
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	if w := apiRequest(h, "POST", "/api/account/telegram/link", "{}", token, ""); w.Code != 201 {
		t.Fatal("with a token", w.Code, w.Body.String())
	}
	if _, err := s.DB.Exec(t.Context(), `DELETE FROM telegram_credentials`); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(h, "POST", "/api/account/telegram/link", "{}", token, ""); w.Code != 503 {
		t.Fatal("without a token", w.Code, w.Body.String())
	}
	// The blocked card still names the bot.
	link, err := s.TelegramLink(t.Context(), admin.ID)
	if err != nil || link.State != store.TelegramBlocked || link.Bot != "TestBot" {
		t.Fatalf("%+v, %v", link, err)
	}
}
