package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/marktplaats"
)

// recordingTelegram records each request's method and payload and answers
// with result.
func recordingTelegram(t *testing.T, result string) (*Telegram, *[]string, *[]map[string]any) {
	t.Helper()
	methods, payloads := &[]string{}, &[]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		*methods = append(*methods, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		*payloads = append(*payloads, payload)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":`+result+`}`)
	}))
	t.Cleanup(server.Close)
	return &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: "123:SECRET", BaseURL: server.URL}, methods, payloads
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestButtonsEditsAndPresses(t *testing.T) {
	ctx := context.Background()
	tg, methods, payloads := recordingTelegram(t, `{"message_id":77}`)
	if _, err := tg.SendButtons(ctx, "x", nil); err == nil {
		t.Fatal("sent without a chat")
	}
	chat := tg.ForChat(456)
	id, err := chat.SendButtons(ctx, "<b>Vraag</b>", [][]Button{{{Text: "Ja", Data: QuestionData("a", 'y')}}})
	if err != nil || id != 77 {
		t.Fatal(id, err)
	}
	if err := chat.EditMessage(ctx, 77, "Beantwoord", nil); err != nil {
		t.Fatal(err)
	}
	if id, err := chat.SendForceReply(ctx, "Typ je antwoord", "Je antwoord"); err != nil || id != 77 {
		t.Fatal(id, err)
	}
	long := strings.Repeat("é", 300)
	if err := chat.AnswerCallback(ctx, "cb1", long); err != nil {
		t.Fatal(err)
	}
	want := []string{"sendMessage", "editMessageText", "sendMessage", "answerCallbackQuery"}
	if strings.Join(*methods, ",") != strings.Join(want, ",") {
		t.Fatal(*methods)
	}
	p := *payloads
	if p[0]["chat_id"] != "456" || p[0]["parse_mode"] != "HTML" || asJSON(p[0]["reply_markup"]) != `{"inline_keyboard":[[{"callback_data":"q:a:y","text":"Ja"}]]}` {
		t.Errorf("buttons: %v", p[0])
	}
	// No rows removes the buttons: an empty keyboard, not none.
	if p[1]["message_id"] != float64(77) || p[1]["text"] != "Beantwoord" || asJSON(p[1]["reply_markup"]) != `{"inline_keyboard":[]}` {
		t.Errorf("edit: %v", p[1])
	}
	if _, html := p[2]["parse_mode"]; html || asJSON(p[2]["reply_markup"]) != `{"force_reply":true,"input_field_placeholder":"Je antwoord"}` {
		t.Errorf("force reply: %v", p[2])
	}
	if toast, _ := p[3]["text"].(string); p[3]["callback_query_id"] != "cb1" || len([]rune(toast)) != MaxToast || !strings.HasSuffix(toast, "…") {
		t.Errorf("toast: %v", p[3])
	}

	// A sent message without an ID is unexpected.
	tg, _, _ = recordingTelegram(t, `{}`)
	if _, err := tg.ForChat(1).SendButtons(ctx, "x", nil); err == nil {
		t.Fatal("no message ID")
	}
}

func TestEditRefusals(t *testing.T) {
	for _, test := range []struct {
		body           string
		modified, gone bool
	}{
		{`{"ok":false,"error_code":400,"description":"Bad Request: message is not modified: specified new message content and reply markup are exactly the same"}`, true, false},
		{`{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`, false, true},
		{`{"ok":false,"error_code":400,"description":"Bad Request: MESSAGE_ID_INVALID"}`, false, true},
		{`{"ok":false,"error_code":400,"description":"Bad Request: message can't be edited"}`, false, true},
		{`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, false, false},
		{`{"ok":false,"error_code":403,"description":"Forbidden: message to edit not found"}`, false, false},
	} {
		code := 400
		if strings.Contains(test.body, "403") {
			code = 403
		}
		err := fakeTelegram(t, code, test.body).EditMessage(context.Background(), 1, "x", nil)
		if err == nil || NotModified(err) != test.modified || MessageGone(err) != test.gone {
			t.Errorf("%s: %v modified=%v gone=%v", test.body, err, NotModified(err), MessageGone(err))
		}
	}
	if NotModified(nil) || MessageGone(nil) {
		t.Fatal("nil")
	}
}

func TestQuestionData(t *testing.T) {
	const id = "0193f6c2-7d1a-7c3e-9b4f-2a6d8e1f0c5b"
	for _, key := range []byte{'y', 'n', 'o', 'p'} {
		data := QuestionData(id, key)
		if len(data) > 64 {
			t.Fatal("too long for Telegram", data)
		}
		if got, k, ok := ParseQuestionData(data); !ok || got != id || k != key {
			t.Errorf("%s: %q %c %v", data, got, k, ok)
		}
	}
	for _, data := range []string{"", "q:", "q:x", "q:" + id + ":z", "q:" + id + "y", "x:" + id + ":y", "q:" + id + ":yy"} {
		if _, _, ok := ParseQuestionData(data); ok {
			t.Errorf("%q parsed", data)
		}
	}
}

func TestPickupData(t *testing.T) {
	const id = "0193f6c2-7d1a-7c3e-9b4f-2a6d8e1f0c5b"
	for _, key := range []byte{'k', 'c', 'd', 'f'} {
		data := PickupData(id, 123456789, key)
		if len(data) > 64 {
			t.Fatal("too long for Telegram", data)
		}
		if got, seq, k, ok := ParsePickupData(data); !ok || got != id || seq != 123456789 || k != key {
			t.Errorf("%s: %q %d %c %v", data, got, seq, k, ok)
		}
	}
	for _, data := range []string{"", "pk:", "pk:" + id + ":1:z", "pk:" + id + ":c", "pk:" + id + ":0:c", "pk:" + id + ":-1:c", "pk::1:c", "q:" + id + ":y", "pk:" + id + ":x:c"} {
		if _, _, _, ok := ParsePickupData(data); ok {
			t.Errorf("%q parsed", data)
		}
	}
}

// #79: an alert's buttons. A URL button has no callback_data, and a text too
// long for HTML still goes with its buttons.
func TestAlertButtons(t *testing.T) {
	ctx := context.Background()
	tg, _, payloads := recordingTelegram(t, `{"message_id":78}`)
	chat := tg.ForChat(456)
	rows := [][]Button{{{Text: "Laat de AI bieden", Data: AlertData("01a1f0cb-7236-7154-b03e-248d111c3b7b")}},
		{{Text: "Bekijk op Marktplaats", URL: "https://www.marktplaats.nl/v/m1"}}}
	if err := chat.SendWithButtons(ctx, "<b>PS5</b>", rows); err != nil {
		t.Fatal(err)
	}
	want := `{"inline_keyboard":[[{"callback_data":"b:01a1f0cb-7236-7154-b03e-248d111c3b7b","text":"Laat de AI bieden"}],[{"text":"Bekijk op Marktplaats","url":"https://www.marktplaats.nl/v/m1"}]]}`
	if got := asJSON((*payloads)[0]["reply_markup"]); got != want || (*payloads)[0]["parse_mode"] != "HTML" {
		t.Fatalf("buttons %s", got)
	}
	if err := chat.SendWithButtons(ctx, "<b>"+strings.Repeat("x", 4000)+"</b>", rows); err != nil {
		t.Fatal(err)
	}
	if p := (*payloads)[1]; p["parse_mode"] != nil || asJSON(p["reply_markup"]) != want {
		t.Fatalf("a long alert: %v %s", p["parse_mode"], asJSON(p["reply_markup"]))
	}
	if err := chat.Send(ctx, "plain"); err != nil || (*payloads)[2]["reply_markup"] != nil {
		t.Fatalf("an alert without buttons got %v %v", (*payloads)[2]["reply_markup"], err)
	}
	if len(AlertData("01a1f0cb-7236-7154-b03e-248d111c3b7b")) > 64 {
		t.Fatal("callback data over 64 bytes")
	}
	for data, ok := range map[string]bool{"b:abc": true, "b:": false, "q:abc:y": false, "b:a:b": false} {
		if alert, got := ParseAlertData(data); got != ok || ok && alert != "abc" {
			t.Errorf("%q: %q %t", data, alert, got)
		}
	}
}
