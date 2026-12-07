package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// What Marktplaats' answers mean, beyond ErrNeedsLogin and ErrBlocked. The
// first two stop every action of the account (see Stops).
var (
	// ErrChallenge: a captcha or another challenge (AWS WAF's 202 or 405).
	// Nothing tries to get around it.
	ErrChallenge = errors.New("marktplaats: a challenge or captcha")
	// ErrRateLimited: too many requests (429).
	ErrRateLimited = errors.New("marktplaats: rate limited")
	// ErrRude: Marktplaats held the message back as rude language. It is
	// never sent again with the check off on the app's own.
	ErrRude = errors.New("marktplaats: held back as rude language")
	// ErrRefused: Marktplaats refused the action (a bid too low, a listing that
	// doesn't allow it, ...). It didn't happen.
	ErrRefused = errors.New("marktplaats: refused")
	// ErrUnclear: a change may or may not have happened (a timeout, a 5xx after
	// it was sent). Read before trying again.
	ErrUnclear = errors.New("marktplaats: unclear whether it happened")
	// ErrCantWithdraw: the listing doesn't let a bid be taken back
	// (isRemovingBidEnabled off). It is an ErrRefused.
	ErrCantWithdraw = fmt.Errorf("%w: the listing doesn't let a bid be taken back", ErrRefused)
)

// RequestTimeout is the most one request takes: well under the sender's
// lease, so a send under way is never taken over.
const RequestTimeout = 20 * time.Second

// MaxConversations is the most chats Conversations reads, a page at a time.
const MaxConversations = 1000

// Stops reports whether err stops every action of the account, and the
// session status it means (one of the store's Session* statuses).
func Stops(err error) (status string, stop bool) {
	switch {
	case errors.Is(err, ErrNeedsLogin):
		return "needs_login", true
	case errors.Is(err, ErrBlocked):
		return "blocked", true
	case errors.Is(err, ErrChallenge):
		return "challenged", true
	case errors.Is(err, ErrRateLimited):
		return "rate_limited", true
	}
	return "", false
}

// Client does what a signed-in user does on Marktplaats, over a Session. It
// only reads a chat: it never marks one read, which the seller may see.
type Client struct {
	s       Session
	timeout time.Duration
}

// NewClient returns a Client over s.
func NewClient(s Session) *Client { return &Client{s: s, timeout: RequestTimeout} }

// ID is an ID Marktplaats gives as a string or a number.
type ID string

// UnmarshalJSON takes a string or a number.
func (id *ID) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*id = ID(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*id = ID(n.String())
	return nil
}

// SystemSender is the sender of Marktplaats' own messages in a chat.
const SystemSender ID = "-1"

// Conversation is one chat in the inbox.
type Conversation struct {
	ID          ID     `json:"id"`
	ItemID      string `json:"adId"`
	SellerID    ID     `json:"sellerId"`
	Unread      int    `json:"unreadMessagesCount"`
	LastMessage *struct {
		ID       ID        `json:"id"`
		SenderID ID        `json:"senderId"`
		At       time.Time `json:"receivedDate"`
	} `json:"lastMessage"`
}

// Message kinds; others (images, payment proposals) are passed as they come.
const (
	TextMessage           = "TextMessageData"
	PaymentRequestMessage = "PaymentRequestMessageData"
)

// Message is one message in a chat.
type Message struct {
	ID       ID        `json:"id"`
	SenderID ID        `json:"senderId"`
	Read     bool      `json:"isRead"`
	At       time.Time `json:"receivedDate"`
	Data     struct {
		Kind        string `json:"kind"`
		Text        string `json:"text"`
		AmountCents int64  `json:"amountCents"`
	} `json:"data"`
}

// Bid is one bid on a listing.
type Bid struct {
	ID    ID        `json:"id"`
	Cents int64     `json:"value"`
	At    time.Time `json:"date"`
	User  struct {
		ID ID `json:"id"`
	} `json:"user"`
}

// Bids are the bids on a listing and the lowest bid it takes now.
type Bids struct {
	Bids         []Bid `json:"bids"`
	MinimumCents int64 `json:"currentMinimumBid"`
}

// conversationsPage is how many chats one read of the inbox asks for.
const conversationsPage = 100

// Conversations reads the inbox, a page of 100 at a time, up to
// MaxConversations chats.
func (c *Client) Conversations(ctx context.Context) ([]Conversation, error) {
	all := []Conversation{}
	for offset := 0; offset < MaxConversations; offset += conversationsPage {
		var out struct {
			Result *struct {
				Data *[]Conversation `json:"data"`
			} `json:"result"`
		}
		err := c.call(ctx, http.MethodGet, "/messages/api/rpc/conversations.getConversations", trpc(map[string]any{"limit": conversationsPage, "offset": offset}), nil, &out)
		if err != nil {
			return nil, err
		}
		if out.Result == nil || out.Result.Data == nil {
			return nil, errNoData("the inbox")
		}
		all = append(all, *out.Result.Data...)
		if len(*out.Result.Data) < conversationsPage {
			break
		}
	}
	return all, nil
}

// errNoData is an answer to a read without what was read: never taken for
// an empty list, which would make a sent message look unsent.
func errNoData(what string) error {
	return fmt.Errorf("marktplaats: an answer without %s", what)
}

// Messages reads one chat, without marking it read.
func (c *Client) Messages(ctx context.Context, conversation string) ([]Message, error) {
	var out struct {
		Result *struct {
			Data *struct {
				Messages *[]Message `json:"messages"`
			} `json:"data"`
		} `json:"result"`
	}
	err := c.call(ctx, http.MethodGet, "/messages/api/rpc/conversations.getMessagesForConversation", trpc(map[string]any{"conversationId": conversation}), nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Result == nil || out.Result.Data == nil || out.Result.Data.Messages == nil {
		return nil, errNoData("the chat's messages")
	}
	return *out.Result.Data.Messages, nil
}

// Unread reads the number of unread messages.
func (c *Client) Unread(ctx context.Context) (int, error) {
	var out struct {
		N *int `json:"unreadMessagesCount"`
	}
	if err := c.call(ctx, http.MethodGet, "/header/messages/message-count", nil, nil, &out); err != nil {
		return 0, err
	}
	if out.N == nil {
		return 0, errNoData("the unread count")
	}
	return *out.N, nil
}

// StartChat starts a chat on a listing with a first message. Marktplaats
// gives nothing back: the chat is found in Conversations by the listing.
func (c *Client) StartChat(ctx context.Context, itemID, text string) error {
	body := map[string]any{"itemId": itemID, "message": text, "offerAmount": nil, "buyerName": "", "buyerPhoneNumber": "", "location": nil}
	return c.call(ctx, http.MethodPost, "/v/api/asq", nil, body, nil)
}

// Send sends a message in a chat, with Marktplaats' rude-language check on,
// and returns the message's ID.
func (c *Client) Send(ctx context.Context, conversation, text string) (string, error) {
	var out struct {
		ID ID `json:"id"`
	}
	body := map[string]any{"text": text, "checkRudeLanguage": true, "attachment": nil, "actions": nil}
	err := c.call(ctx, http.MethodPost, "/messages/api/conversations/"+url.PathEscape(conversation)+"/message", nil, body, &out)
	return string(out.ID), err
}

// Bids reads the bids on a listing.
func (c *Client) Bids(ctx context.Context, itemID string) (Bids, error) {
	var out struct {
		Bids         *[]Bid `json:"bids"`
		MinimumCents int64  `json:"currentMinimumBid"`
	}
	if err := c.call(ctx, http.MethodGet, "/v/api/bids/"+url.PathEscape(itemID), nil, nil, &out); err != nil {
		return Bids{}, err
	}
	if out.Bids == nil {
		return Bids{}, errNoData("the bids")
	}
	return Bids{Bids: *out.Bids, MinimumCents: out.MinimumCents}, nil
}

// PlaceBid places a bid. Marktplaats gives no ID back: the bid is found in
// Bids by the account's own user ID. A 2xx without success is unclear: the
// bid may be there.
func (c *Client) PlaceBid(ctx context.Context, itemID string, cents int64) error {
	var out struct {
		Success *bool `json:"success"`
	}
	body := map[string]any{"itemId": itemID, "bidAmountCents": cents, "message": "", "phoneNumber": ""}
	if err := c.call(ctx, http.MethodPost, "/v/api/place-bid", nil, body, &out); err != nil {
		return err
	}
	switch {
	case out.Success == nil:
		return fmt.Errorf("%w: a bid's answer without success", ErrUnclear)
	case !*out.Success:
		return fmt.Errorf("%w: the bid was not placed", ErrRefused)
	}
	return nil
}

// DeleteBid takes a bid back. Only listings that allow it take it: a refusal
// is ErrCantWithdraw. A 2xx without success is unclear.
func (c *Client) DeleteBid(ctx context.Context, bidID string) error {
	var out struct {
		Success *bool `json:"success"`
	}
	err := c.call(ctx, http.MethodDelete, "/v/api/delete-bid", nil, map[string]any{"bidId": bidID}, &out)
	switch {
	case errors.Is(err, ErrRefused):
		return ErrCantWithdraw
	case err != nil:
		return err
	case out.Success == nil:
		return fmt.Errorf("%w: a withdrawal's answer without success", ErrUnclear)
	case !*out.Success:
		return ErrCantWithdraw
	}
	return nil
}

// trpc is a tRPC GET's query: the input wrapped in "json".
func trpc(input map[string]any) url.Values {
	b, _ := json.Marshal(map[string]any{"json": input})
	return url.Values{"input": {string(b)}}
}

// maxAnswer is the most of an answer that is read.
const maxAnswer = 4 << 20

// call sends one request and reads its answer into out (when not nil). A
// change whose answer is lost is ErrUnclear; a read that fails is just an
// error, safe to try again.
func (c *Client) call(ctx context.Context, method, path string, query url.Values, body, out any) error {
	change := method != http.MethodGet
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, reader)
	if err != nil {
		return err
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.s.Do(ctx, req)
	if err != nil {
		if notSent(err) {
			return err
		}
		if change {
			return fmt.Errorf("%w: %s %s: %v", ErrUnclear, method, path, err)
		}
		return fmt.Errorf("marktplaats: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil && resp.StatusCode < 300 && change {
		return fmt.Errorf("%w: reading the answer: %v", ErrUnclear, err)
	}
	if err := classify(resp, raw, change); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if out == nil {
		return nil
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		if change {
			// What was asked for is checked by the caller.
			return nil
		}
		return fmt.Errorf("marktplaats: %s %s: %w", method, path, errNoData("a body"))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		if change {
			return fmt.Errorf("%w: an answer that doesn't read: %v", ErrUnclear, err)
		}
		return fmt.Errorf("marktplaats: %s %s: an answer that doesn't read: %w", method, path, err)
	}
	return nil
}

// notSent reports whether err is one a session returns before it sends
// anything: a stopped or held session, or the day's requests used up.
func notSent(err error) bool {
	for _, e := range []error{ErrUnavailable, ErrNeedsLogin, ErrBlocked, ErrChallenge, ErrRateLimited, ErrDayCap} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// classify turns an answer into one of the errors above, or nil for a 2xx.
func classify(resp *http.Response, raw []byte, change bool) error {
	var coded struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &coded)
	status := resp.StatusCode
	// A client that follows redirects lands on the login page.
	if resp.Request != nil && resp.Request.URL != nil && strings.HasPrefix(resp.Request.URL.Path, "/identity/") {
		return ErrNeedsLogin
	}
	// AWS WAF says what it does in x-amzn-waf-action, and answers in HTML
	// where the APIs answer JSON. Only those stop the whole account.
	waf := strings.ToLower(resp.Header.Get("X-Amzn-Waf-Action"))
	html := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html")
	switch {
	case waf == "challenge" || waf == "captcha" || (status == http.StatusAccepted || status == http.StatusMethodNotAllowed) && html:
		return ErrChallenge
	case waf == "block" || status == http.StatusForbidden && html:
		return ErrBlocked
	case status >= 200 && status < 300:
		return nil
	case status >= 300 && status < 400:
		// Pages send a gone session to the login page; nothing else here redirects.
		if strings.Contains(resp.Header.Get("Location"), "/identity/") || resp.Header.Get("Location") == "" {
			return ErrNeedsLogin
		}
		return fmt.Errorf("%w: a redirect to %s", ErrRefused, resp.Header.Get("Location"))
	case status == http.StatusUnauthorized, status == http.StatusBadRequest && coded.Code == "NO_ACCESS_TOKEN":
		return ErrNeedsLogin
	case status == http.StatusTooManyRequests:
		return ErrRateLimited
	case coded.Code == "RUDE_LANGUAGE":
		return ErrRude
	case status >= 500:
		if change {
			return fmt.Errorf("%w: status %d", ErrUnclear, status)
		}
		return fmt.Errorf("marktplaats: status %d", status)
	}
	return fmt.Errorf("%w: status %d", ErrRefused, status)
}
