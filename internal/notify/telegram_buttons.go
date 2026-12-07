package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// Messages with buttons, edits and button presses, for the AI buyer's
// questions (#79).

// MaxMessage is the most characters Telegram takes in a message or an edit;
// MaxToast in the short answer to a press.
const (
	MaxMessage = 4096
	MaxToast   = 200
)

// Button is one button under a message: a press sends Data back to the bot,
// or opens URL. Exactly one of the two is set: Telegram refuses a button
// with both, or with an empty one.
type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data,omitempty"`
	URL  string `json:"url,omitempty"`
}

func keyboard(rows [][]Button) map[string]any {
	if rows == nil {
		rows = [][]Button{}
	}
	return map[string]any{"inline_keyboard": rows}
}

// sentMessage is the part of a sent message the bot keeps.
type sentMessage struct {
	MessageID int64 `json:"message_id"`
}

func messageID(b json.RawMessage) (int64, error) {
	var m sentMessage
	if json.Unmarshal(b, &m) != nil || m.MessageID == 0 {
		return 0, i18n.E("telegram.unexpected")
	}
	return m.MessageID, nil
}

// SendButtons sends text in Telegram's HTML mode with rows of buttons, and
// returns the message's ID. text must fit in MaxMessage: unlike Send, it is
// never cut, so the buttons always come with it.
func (t *Telegram) SendButtons(ctx context.Context, text string, rows [][]Button) (int64, error) {
	if t.ChatID == "" {
		return 0, i18n.E("telegram.chat_id_missing")
	}
	b, err := t.call(ctx, "sendMessage", map[string]any{"chat_id": t.ChatID, "text": text, "parse_mode": "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true}, "reply_markup": keyboard(rows)})
	if err != nil {
		return 0, err
	}
	return messageID(b)
}

// EditMessage replaces the text and buttons of a message the bot sent; no rows
// removes the buttons. A bot can edit its own messages for as long as they
// exist.
func (t *Telegram) EditMessage(ctx context.Context, message int64, text string, rows [][]Button) error {
	if t.ChatID == "" {
		return i18n.E("telegram.chat_id_missing")
	}
	_, err := t.call(ctx, "editMessageText", map[string]any{"chat_id": t.ChatID, "message_id": message, "text": text, "parse_mode": "HTML",
		"link_preview_options": map[string]bool{"is_disabled": true}, "reply_markup": keyboard(rows)})
	return err
}

// RemoveButtons takes the buttons off a message the bot sent and leaves its
// text: the way out when Telegram refuses a new text for it.
func (t *Telegram) RemoveButtons(ctx context.Context, message int64) error {
	if t.ChatID == "" {
		return i18n.E("telegram.chat_id_missing")
	}
	_, err := t.call(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": t.ChatID, "message_id": message, "reply_markup": keyboard(nil)})
	return err
}

// SendForceReply sends text and asks the user's app to reply to it, with
// placeholder in the input field, and returns the message's ID.
func (t *Telegram) SendForceReply(ctx context.Context, text, placeholder string) (int64, error) {
	if t.ChatID == "" {
		return 0, i18n.E("telegram.chat_id_missing")
	}
	b, err := t.call(ctx, "sendMessage", map[string]any{"chat_id": t.ChatID, "text": text,
		"reply_markup": map[string]any{"force_reply": true, "input_field_placeholder": placeholder}})
	if err != nil {
		return 0, err
	}
	return messageID(b)
}

// AnswerCallback answers a press with a short text the app shows on top of
// the chat; Telegram wants an answer to every press, soon.
func (t *Telegram) AnswerCallback(ctx context.Context, id, text string) error {
	if runes := []rune(text); len(runes) > MaxToast {
		text = string(runes[:MaxToast-1]) + "…"
	}
	_, err := t.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text})
	return err
}

// User is who pressed a button or sent a message.
type User struct {
	ID           int64  `json:"id"`
	LanguageCode string `json:"language_code"`
}

// PressedMessage is the message a button was pressed on. For an old message
// Telegram only gives its chat and ID (date 0).
type PressedMessage struct {
	MessageID int64 `json:"message_id"`
	Chat      Chat  `json:"chat"`
}

// CallbackQuery is a press on one of the bot's buttons.
type CallbackQuery struct {
	ID      string          `json:"id"`
	From    User            `json:"from"`
	Message *PressedMessage `json:"message"`
	// InlineMessageID is set for a message sent in inline mode, which this
	// bot doesn't use.
	InlineMessageID string `json:"inline_message_id"`
	Data            string `json:"data"`
}

// NotModified reports whether Telegram refused an edit because the message
// already shows that: the edit is done.
func NotModified(err error) bool {
	refused, ok := errors.AsType[*APIError](err)
	return ok && refused.Code == 400 && strings.Contains(strings.ToLower(refused.Description), "message is not modified")
}

// MessageGone reports whether Telegram refused an edit because the message
// isn't there any more (the user deleted it).
func MessageGone(err error) bool {
	refused, ok := errors.AsType[*APIError](err)
	if !ok || refused.Code != 400 {
		return false
	}
	d := strings.ToLower(refused.Description)
	return strings.Contains(d, "message to edit not found") || strings.Contains(d, "message_id_invalid") || strings.Contains(d, "message can't be edited")
}

// QuestionData is the callback data of a question's button: "q:<approval>:<k>",
// with k one of y (yes), n (no), o (own answer) and p (pause). At most 40
// bytes; Telegram allows 64.
func QuestionData(approval string, key byte) string {
	return "q:" + approval + ":" + string(key)
}

// ParseQuestionData reads QuestionData; ok is false for anything else.
func ParseQuestionData(data string) (approval string, key byte, ok bool) {
	rest, found := strings.CutPrefix(data, "q:")
	if !found || len(rest) < 3 || rest[len(rest)-2] != ':' {
		return "", 0, false
	}
	key = rest[len(rest)-1]
	switch key {
	case 'y', 'n', 'o', 'p':
		return rest[:len(rest)-2], key, true
	}
	return "", 0, false
}

// AlertData is the callback data of an alert's Laat de AI bieden button
// (#79): "b:<alert>", 38 bytes for an alert's UUID.
func AlertData(alert string) string { return "b:" + alert }

// ParseAlertData reads AlertData; ok is false for anything else.
func ParseAlertData(data string) (alert string, ok bool) {
	alert, ok = strings.CutPrefix(data, "b:")
	return alert, ok && alert != "" && !strings.Contains(alert, ":")
}

// PickupData is the callback data of a pickup message's button (#81):
// "pk:<negotiation>:<seq>:<k>", seq the event of the reminder or "Gelukt?",
// k one of k (lukt), c (lukt niet), d (gelukt) and f (niet gelukt). At most
// 64 bytes for a negotiation's UUID.
func PickupData(negotiation string, seq int64, key byte) string {
	return "pk:" + negotiation + ":" + strconv.FormatInt(seq, 10) + ":" + string(key)
}

// ParsePickupData reads PickupData; ok is false for anything else.
func ParsePickupData(data string) (negotiation string, seq int64, key byte, ok bool) {
	rest, found := strings.CutPrefix(data, "pk:")
	if !found || len(rest) < 5 || rest[len(rest)-2] != ':' {
		return "", 0, 0, false
	}
	key = rest[len(rest)-1]
	switch key {
	case 'k', 'c', 'd', 'f':
	default:
		return "", 0, 0, false
	}
	negotiation, number, found := strings.Cut(rest[:len(rest)-2], ":")
	seq, err := strconv.ParseInt(number, 10, 64)
	if !found || negotiation == "" || err != nil || seq <= 0 {
		return "", 0, 0, false
	}
	return negotiation, seq, key, true
}
