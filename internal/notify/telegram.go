package notify

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

type Notifier interface {
	Send(context.Context, string) error
}
type Telegram struct {
	HTTP    *http.Client
	Token   string
	ChatID  string
	BaseURL string
}

// NewTelegram returns the bot of a token, which sends to no chat yet: see ForChat.
func NewTelegram(token string) (*Telegram, error) {
	if !regexp.MustCompile(`^\d+:[A-Za-z0-9_-]+$`).MatchString(token) {
		return nil, i18n.E("telegram.token_invalid")
	}
	return &Telegram{HTTP: marktplaats.NewHTTPClient(), Token: token, BaseURL: "https://api.telegram.org"}, nil
}

type telegramResponse struct {
	OK          bool            `json:"ok"`
	Code        int             `json:"error_code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  struct {
		RetryAfter int64 `json:"retry_after"`
	} `json:"parameters"`
}

// APIError is a request Telegram refused: 400 for a bad request, 401 for a bad
// token, 403 when the user blocked the bot, 409 when another poller reads the
// updates, 429 when it asks to wait. Telegram doesn't document its descriptions,
// so go by the code. A network error or a 5xx is a *marktplaats.RequestError.
type APIError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
	cause       error
}

func (e *APIError) Error() string {
	return "Telegram refused the request (" + strconv.Itoa(e.Code) + "): " + e.Description
}

// Unwrap gives the request error, which has the wait after a 429 and a text the
// user can read.
func (e *APIError) Unwrap() error { return e.cause }

func (t *Telegram) call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	return t.callWith(ctx, t.HTTP, method, payload)
}

func (t *Telegram) callWith(ctx context.Context, client *http.Client, method string, payload any) (json.RawMessage, error) {
	var response telegramResponse
	err := marktplaats.RequestJSON(ctx, client, http.MethodPost, t.BaseURL+"/bot"+t.Token+"/"+method, payload, &response)
	if requestErr, ok := errors.AsType[*marktplaats.RequestError](err); ok && requestErr.Status >= 400 && requestErr.Status < 500 {
		// Telegram says what's wrong in the body of the refusal.
		_ = json.Unmarshal(requestErr.Body, &response)
		wait := requestErr.RetryAfter
		if response.Parameters.RetryAfter > 0 {
			wait = time.Duration(response.Parameters.RetryAfter) * time.Second
		}
		return nil, &APIError{Code: requestErr.Status, Description: response.Description, RetryAfter: wait, cause: requestErr}
	}
	if err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, &APIError{Code: response.Code, Description: response.Description, cause: i18n.E("telegram.rejected")}
	}
	return response.Result, nil
}

// ForChat returns a copy of t that sends to one chat.
func (t *Telegram) ForChat(chatID int64) *Telegram {
	chat := *t
	chat.ChatID = strconv.FormatInt(chatID, 10)
	return &chat
}

// SendPlain sends text as it is, for messages with text the user typed: in
// Send's HTML mode a product name with a "<" in it would be refused.
func (t *Telegram) SendPlain(ctx context.Context, text string) error {
	if t.ChatID == "" {
		return i18n.E("telegram.chat_id_missing")
	}
	_, err := t.call(ctx, "sendMessage", map[string]any{"chat_id": t.ChatID, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}})
	return err
}

// SendPlainWithLink sends text as SendPlain does, with one button under it that
// opens url. Telegram refuses a button to an address that isn't public.
func (t *Telegram) SendPlainWithLink(ctx context.Context, text, label, url string) error {
	if t.ChatID == "" {
		return i18n.E("telegram.chat_id_missing")
	}
	button := map[string]string{"text": label, "url": url}
	_, err := t.call(ctx, "sendMessage", map[string]any{"chat_id": t.ChatID, "text": text, "link_preview_options": map[string]bool{"is_disabled": true},
		"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{{button}}}})
	return err
}

// Bot is who a token belongs to.
type Bot struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// GetMe says which bot the token belongs to. It also tests the token.
func (t *Telegram) GetMe(ctx context.Context) (Bot, error) {
	b, err := t.call(ctx, "getMe", map[string]any{})
	if err != nil {
		return Bot{}, err
	}
	var bot Bot
	if json.Unmarshal(b, &bot) != nil || bot.ID == 0 {
		return Bot{}, i18n.E("telegram.unexpected")
	}
	return bot, nil
}

// Chat is the chat of an update. Type is "private" for a chat with one person.
type Chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	FirstName string `json:"first_name"`
}

// Message is a message someone sent the bot. Text is empty for a photo, a
// sticker and the like.
type Message struct {
	MessageID int64  `json:"message_id"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text"`
	From      User   `json:"from"`
	// ReplyTo is the message this one answers, when the user replied to one.
	ReplyTo *Replied `json:"reply_to_message,omitempty"`
}

// Replied is the message a reply answers; only its ID matters.
type Replied struct {
	MessageID int64 `json:"message_id"`
}

// MemberChange says the bot's place in a chat changed. In a private chat that
// only happens when the user blocks the bot ("kicked") or unblocks it ("member").
type MemberChange struct {
	Chat          Chat `json:"chat"`
	NewChatMember struct {
		Status string `json:"status"`
	} `json:"new_chat_member"`
}

// Update is one thing that happened to the bot.
type Update struct {
	ID           int64         `json:"update_id"`
	Message      *Message      `json:"message"`
	MyChatMember *MemberChange `json:"my_chat_member"`
	// CallbackQuery is a press on one of the bot's buttons.
	CallbackQuery *CallbackQuery `json:"callback_query"`
}

// Updates waits up to timeout for updates from offset on. An offset confirms the
// updates before it; offset 0 asks for the earliest one not confirmed yet.
func (t *Telegram) Updates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	// The shared client gives up after 25 seconds, whatever the poll is doing.
	client := *t.HTTP
	client.Timeout = timeout + 10*time.Second
	payload := map[string]any{"timeout": int(timeout / time.Second), "allowed_updates": []string{"message", "my_chat_member", "callback_query"}}
	if offset > 0 {
		payload["offset"] = offset
	}
	b, err := t.callWith(ctx, &client, "getUpdates", payload)
	if err != nil {
		return nil, err
	}
	var updates []Update
	if json.Unmarshal(b, &updates) != nil {
		return nil, i18n.E("telegram.unexpected")
	}
	return updates, nil
}

func (t *Telegram) Send(ctx context.Context, text string) error {
	return t.SendWithButtons(ctx, text, nil)
}

// ButtonSender is a Notifier that can put buttons under a message.
type ButtonSender interface {
	SendWithButtons(ctx context.Context, text string, rows [][]Button) error
}

// SendWithButtons sends text as Send does, with rows of buttons under it (none
// for nil). An over-long text goes as plain text, with its buttons.
func (t *Telegram) SendWithButtons(ctx context.Context, text string, rows [][]Button) error {
	if t.ChatID == "" {
		return i18n.E("telegram.chat_id_missing")
	}
	// Messages use Telegram's HTML mode. Cutting HTML could break a tag, so an
	// over-long message is sent as plain text instead.
	payload := map[string]any{"chat_id": t.ChatID, "text": text, "parse_mode": "HTML", "link_preview_options": map[string]bool{"is_disabled": true}}
	if rows != nil {
		payload["reply_markup"] = keyboard(rows)
	}
	if runes := []rune(text); len(runes) > 3900 {
		plain := []rune(html.UnescapeString(htmlTag.ReplaceAllString(text, "")))
		payload["text"] = string(plain[:min(len(plain), 3900)])
		delete(payload, "parse_mode")
	}
	_, err := t.call(ctx, "sendMessage", payload)
	return err
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)
