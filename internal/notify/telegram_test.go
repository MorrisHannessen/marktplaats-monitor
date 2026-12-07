package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
)

func TestTelegramUsesHTMLAndRedactsNetworkErrors(t *testing.T) {
	var texts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		text, _ := payload["text"].(string)
		texts = append(texts, text)
		// Over-long messages fall back to plain text, so a cut cannot break a tag.
		if mode, _ := payload["parse_mode"].(string); (mode == "HTML") == (len([]rune(text)) >= 3900) {
			t.Error("wrong parse mode", mode, len(text))
		}
		if payload["chat_id"] != "456" {
			t.Error("wrong recipient")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	tg := &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: "123:SECRET", ChatID: "456", BaseURL: server.URL}
	if err := tg.Send(context.Background(), "price &lt; 250"); err != nil {
		t.Fatal(err)
	}
	if err := tg.Send(context.Background(), "<b>"+strings.Repeat("a &amp; b ", 1000)+"</b>"); err != nil {
		t.Fatal(err)
	}
	if len(texts) != 2 || texts[0] != "price &lt; 250" || !strings.HasPrefix(texts[1], "a & b a & b") || strings.Contains(texts[1], "<b>") || len([]rune(texts[1])) != 3900 {
		t.Fatal(texts)
	}
	server.Close()
	err := tg.Send(context.Background(), "test")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal("token leaked or error absent")
	}
}

// fakeTelegram answers every request with status and body.
func fakeTelegram(t *testing.T, status int, body string) *Telegram {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: "123:SECRET", ChatID: "456", BaseURL: server.URL}
}

// Telegram explains a refusal in the body of a non-200 answer, and the code
// decides what the app does: a 403 means the user blocked the bot.
func TestTelegramRefusalsCarryTheirCode(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		wait   time.Duration
	}{
		{403, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`, 0},
		{400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, 0},
		{401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`, 0},
		{409, `{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`, 0},
		{429, `{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 42","parameters":{"retry_after":42}}`, 42 * time.Second},
	} {
		err := fakeTelegram(t, test.status, test.body).Send(context.Background(), "test")
		var refused *APIError
		if !errors.As(err, &refused) || refused.Code != test.status || refused.RetryAfter != test.wait || refused.Description == "" {
			t.Errorf("%d: got %#v", test.status, err)
		}
		if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%d: the token is in the error: %v", test.status, err)
		}
	}
	// Telegram's own wait comes first, and the request error underneath has one too.
	var requestErr *marktplaats.RequestError
	err := fakeTelegram(t, 429, `{"ok":false,"parameters":{"retry_after":42}}`).Send(context.Background(), "test")
	if !errors.As(err, &requestErr) || requestErr.RetryAfter < 42*time.Second {
		t.Fatalf("no wait in the request error: %#v", err)
	}
}

// A 5xx or a network error says nothing about one chat, so it is no APIError.
func TestTelegramOutageIsNoRefusal(t *testing.T) {
	err := fakeTelegram(t, 502, `Bad gateway`).Send(context.Background(), "test")
	var refused *APIError
	var requestErr *marktplaats.RequestError
	if errors.As(err, &refused) || !errors.As(err, &requestErr) {
		t.Fatalf("got %#v", err)
	}
}

func TestSendPlainHasNoParseMode(t *testing.T) {
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer server.Close()
	tg := &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: "123:SECRET", BaseURL: server.URL}
	if err := tg.ForChat(789).SendPlain(context.Background(), "iPhone <500 & meer"); err != nil {
		t.Fatal(err)
	}
	if _, html := payload["parse_mode"]; html || payload["text"] != "iPhone <500 & meer" || payload["chat_id"] != "789" {
		t.Fatalf("%v", payload)
	}
	if tg.ChatID != "" {
		t.Fatal("ForChat changed the original")
	}
	if tg.SendPlain(context.Background(), "x") == nil {
		t.Fatal("sent without a chat")
	}
}

func TestGetMeAndUpdates(t *testing.T) {
	var offsets []any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			io.WriteString(w, `{"ok":true,"result":{"id":99,"is_bot":true,"username":"TestBot"}}`)
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			offsets = append(offsets, payload["offset"])
			if payload["timeout"] != float64(1) {
				t.Error("timeout", payload["timeout"])
			}
			io.WriteString(w, `{"ok":true,"result":[
				{"update_id":7,"message":{"text":"/start abc","chat":{"id":5,"type":"private","first_name":"Sam"},"from":{"language_code":"en-GB"}}},
				{"update_id":8,"my_chat_member":{"chat":{"id":5,"type":"private"},"new_chat_member":{"status":"kicked"}}}]}`)
		}
	}))
	defer server.Close()
	tg := &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: "123:SECRET", BaseURL: server.URL}
	bot, err := tg.GetMe(context.Background())
	if err != nil || bot.ID != 99 || bot.Username != "TestBot" {
		t.Fatal(bot, err)
	}
	updates, err := tg.Updates(context.Background(), 0, time.Second)
	if err != nil || len(updates) != 2 {
		t.Fatal(updates, err)
	}
	m := updates[0].Message
	if updates[0].ID != 7 || m == nil || m.Text != "/start abc" || m.Chat.ID != 5 || m.Chat.FirstName != "Sam" || m.From.LanguageCode != "en-GB" {
		t.Fatalf("%+v", updates[0])
	}
	if c := updates[1].MyChatMember; c == nil || c.NewChatMember.Status != "kicked" || c.Chat.Type != "private" {
		t.Fatalf("%+v", updates[1])
	}
	if _, err = tg.Updates(context.Background(), 9, time.Second); err != nil {
		t.Fatal(err)
	}
	// Offset 0 leaves it out: Telegram then starts at the earliest unconfirmed one.
	if len(offsets) != 2 || offsets[0] != nil || offsets[1] != float64(9) {
		t.Fatal(offsets)
	}
}
