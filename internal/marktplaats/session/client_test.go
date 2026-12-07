package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// The values a replay puts in the fixtures' placeholders.
var filled = strings.NewReplacer(
	"<LISTING_ID>", "m2000000001", "<CONVERSATION_ID>", "c-1", "<MESSAGE_ID>", "msg-1", "<BID_ID>", "bid-1", "<OTHER_BID_ID>", "bid-2",
	"<USER_ID>", "1001", "<OTHER_USER_ID>", "1002", "<SELLER_ID>", "2001", "<TEXT>", "Hoi, is hij er nog?", "<NAME>", "Sam", "<TITLE>", "PS5",
	"<HTML>", "<html></html>", "<PHONE>", "",
)

// replay is a fake Marktplaats that answers with fixtures in the order
// given, and fails the test on a request that isn't the next one's.
type replay struct {
	t        *testing.T
	mu       sync.Mutex
	next     []fixture
	names    []string
	received []map[string]any
}

func newReplay(t *testing.T, names ...string) (*replay, *Client) {
	t.Helper()
	all := readFixtures(t)
	r := &replay{t: t, names: names}
	for _, name := range names {
		f, ok := all[name]
		if !ok {
			t.Fatalf("no fixture %s", name)
		}
		r.next = append(r.next, f)
	}
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return r, NewClient(Static(base, client))
}

func (r *replay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.next) == 0 {
		r.t.Errorf("unexpected %s %s", req.Method, req.URL)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	f, name := r.next[0], r.names[0]
	r.next, r.names = r.next[1:], r.names[1:]
	want, _ := url.Parse(filled.Replace(f.Request.URL))
	if req.Method != f.Request.Method || req.URL.Path != want.Path || !sameQuery(req.URL.Query(), want.Query()) {
		r.t.Errorf("%s: got %s %s, want %s %s", name, req.Method, req.URL, f.Request.Method, want)
	}
	var body map[string]any
	raw, _ := io.ReadAll(req.Body)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			r.t.Errorf("%s: body %q: %v", name, raw, err)
		}
		var wantBody map[string]any
		_ = json.Unmarshal([]byte(filled.Replace(string(f.Request.Body))), &wantBody)
		for key := range wantBody {
			if _, ok := body[key]; !ok {
				r.t.Errorf("%s: the body has no %q", name, key)
			}
		}
	}
	r.received = append(r.received, body)
	for k, v := range f.Response.Headers {
		w.Header().Set(k, filled.Replace(v))
	}
	w.WriteHeader(f.Response.Status)
	if len(f.Response.Body) > 0 && string(f.Response.Body) != "null" {
		var s string
		if json.Unmarshal(f.Response.Body, &s) == nil {
			_, _ = w.Write([]byte(filled.Replace(s)))
			return
		}
		_, _ = w.Write([]byte(filled.Replace(string(f.Response.Body))))
	}
}

func sameQuery(a, b url.Values) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range b {
		var x, y any
		if json.Unmarshal([]byte(a.Get(k)), &x) == nil && json.Unmarshal([]byte(b.Get(k)), &y) == nil {
			xs, _ := json.Marshal(x)
			ys, _ := json.Marshal(y)
			if string(xs) != string(ys) {
				return false
			}
			continue
		}
		if a.Get(k) != b.Get(k) {
			return false
		}
	}
	return true
}

func (r *replay) done() {
	r.t.Helper()
	if len(r.next) > 0 {
		r.t.Errorf("not asked: %v", r.names)
	}
}

func TestFirstContact(t *testing.T) {
	r, c := newReplay(t, "inbox-list-empty", "chat-start", "inbox-list", "chat-messages", "chat-send", "inbox-unread-count")
	ctx := context.Background()
	chats, err := c.Conversations(ctx)
	if err != nil || len(chats) != 0 {
		t.Fatalf("empty inbox: %v %v", chats, err)
	}
	if err := c.StartChat(ctx, "m2000000001", "Hoi, is hij er nog?"); err != nil {
		t.Fatal(err)
	}
	chats, err = c.Conversations(ctx)
	if err != nil || len(chats) != 1 || chats[0].ID != "c-1" || chats[0].ItemID != "m2000000001" || chats[0].SellerID != "2001" || chats[0].Unread != 1 {
		t.Fatalf("inbox: %+v %v", chats, err)
	}
	messages, err := c.Messages(ctx, "c-1")
	if err != nil || len(messages) != 3 {
		t.Fatalf("messages: %+v %v", messages, err)
	}
	if m := messages[0]; m.SenderID != "2001" || m.Data.Kind != TextMessage || m.Data.Text != "Hoi, is hij er nog?" {
		t.Errorf("the seller's message: %+v", m)
	}
	if messages[2].SenderID != SystemSender {
		t.Errorf("a system message has sender -1, got %q", messages[2].SenderID)
	}
	id, err := c.Send(ctx, "c-1", "Ik bied 250")
	if err != nil || id != "msg-1" {
		t.Fatalf("send: %q %v", id, err)
	}
	if got := r.received[4]; got["checkRudeLanguage"] != true || got["text"] != "Ik bied 250" {
		t.Errorf("sent %v", got)
	}
	if n, err := c.Unread(ctx); err != nil || n != 0 {
		t.Errorf("unread: %d %v", n, err)
	}
	if got := r.received[1]; got["itemId"] != "m2000000001" || got["message"] != "Hoi, is hij er nog?" {
		t.Errorf("start: %v", got)
	}
	r.done()
}

func TestBids(t *testing.T) {
	r, c := newReplay(t, "bids-list-empty", "bid-place", "bids-list", "bid-delete", "bids-list-other", "bid-place-failed")
	ctx := context.Background()
	bids, err := c.Bids(ctx, "m2000000001")
	if err != nil || len(bids.Bids) != 0 || bids.MinimumCents != 2000 {
		t.Fatalf("no bids: %+v %v", bids, err)
	}
	if err := c.PlaceBid(ctx, "m2000000001", 2500); err != nil {
		t.Fatal(err)
	}
	if got := r.received[1]; got["bidAmountCents"] != float64(2500) || got["itemId"] != "m2000000001" {
		t.Errorf("placed %v", got)
	}
	bids, err = c.Bids(ctx, "m2000000001")
	if err != nil || len(bids.Bids) != 2 || bids.Bids[0].User.ID != "1001" || bids.Bids[0].Cents != 2500 || bids.Bids[0].ID != "bid-1" {
		t.Fatalf("bids: %+v %v", bids, err)
	}
	if err := c.DeleteBid(ctx, "bid-1"); err != nil {
		t.Fatal(err)
	}
	// A listing that doesn't allow it.
	if err := (&Client{s: answer{http.StatusOK, `{"success":false}`}}).DeleteBid(ctx, "bid-1"); !errors.Is(err, ErrCantWithdraw) || !errors.Is(err, ErrRefused) {
		t.Errorf("can't withdraw: %v", err)
	}
	if r.received[3]["bidId"] != "bid-1" {
		t.Errorf("deleted %v", r.received[3])
	}
	if _, err := c.Bids(ctx, "m2000000001"); err != nil {
		t.Fatal(err)
	}
	if err := c.PlaceBid(ctx, "m2000000001", 100); !errors.Is(err, ErrRefused) {
		t.Errorf("a refused bid: %v", err)
	}
	r.done()
}

func TestStops(t *testing.T) {
	for name, tc := range map[string]struct {
		fixture string
		call    func(*Client) error
		want    error
		status  string
	}{
		"logged out, the bids API": {"any-logged-out-bff", func(c *Client) error { _, err := c.Bids(context.Background(), "m2000000001"); return err }, ErrNeedsLogin, "needs_login"},
		"logged out, Berichten":    {"any-logged-out-messages", func(c *Client) error { _, err := c.Conversations(context.Background()); return err }, ErrNeedsLogin, "needs_login"},
		"WAF block":                {"error-waf-blocked", func(c *Client) error { _, err := c.Bids(context.Background(), "m2000000001"); return err }, ErrBlocked, "blocked"},
		"WAF challenge":            {"error-waf-challenge", func(c *Client) error { return c.PlaceBid(context.Background(), "m2000000001", 2500) }, ErrChallenge, "challenged"},
		"rate limited":             {"error-rate-limited", func(c *Client) error { _, err := c.Conversations(context.Background()); return err }, ErrRateLimited, "rate_limited"},
	} {
		t.Run(name, func(t *testing.T) {
			r, c := newReplay(t, tc.fixture)
			err := tc.call(c)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if status, stop := Stops(err); !stop || status != tc.status {
				t.Errorf("Stops: %q %v", status, stop)
			}
			r.done()
		})
	}
}

func TestRudeLanguageIsNotAStop(t *testing.T) {
	r, c := newReplay(t, "chat-send-rude-language")
	_, err := c.Send(context.Background(), "c-1", "...")
	if !errors.Is(err, ErrRude) {
		t.Fatalf("got %v", err)
	}
	if _, stop := Stops(err); stop {
		t.Error("rude language stops only this message")
	}
	r.done()
}

// A change whose answer doesn't come is unclear; a read that fails is a plain error.
func TestTimeoutOfAChangeIsUnclear(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	c := NewClient(Static(base, &http.Client{Timeout: 50 * time.Millisecond}))
	if _, err := c.Send(context.Background(), "c-1", "hoi"); !errors.Is(err, ErrUnclear) {
		t.Errorf("send: %v", err)
	}
	if err := c.PlaceBid(context.Background(), "m2000000001", 2500); !errors.Is(err, ErrUnclear) {
		t.Errorf("bid: %v", err)
	}
	if _, err := c.Bids(context.Background(), "m2000000001"); err == nil || errors.Is(err, ErrUnclear) {
		t.Errorf("a read: %v", err)
	}
}

// answer is a Session that gives every request the same answer.
type answer struct {
	status int
	body   string
}

func (a answer) Do(_ context.Context, r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: a.status, Body: io.NopCloser(strings.NewReader(a.body)), Header: http.Header{}, Request: r}, nil
}

// A read without its data is an error, never an empty list; an empty list is fine.
func TestAReadWithoutItsDataIsAnError(t *testing.T) {
	ctx := context.Background()
	for _, body := range []string{"", "{}", `{"result":{}}`} {
		c := &Client{s: answer{http.StatusOK, body}}
		if _, err := c.Conversations(ctx); err == nil {
			t.Errorf("inbox %q: no error", body)
		}
		if _, err := c.Messages(ctx, "c-1"); err == nil {
			t.Errorf("chat %q: no error", body)
		}
		if _, err := c.Bids(ctx, "m1"); err == nil {
			t.Errorf("bids %q: no error", body)
		}
		if _, err := c.Unread(ctx); err == nil {
			t.Errorf("unread %q: no error", body)
		}
	}
	if chats, err := (&Client{s: answer{http.StatusOK, `{"result":{"data":[]}}`}}).Conversations(ctx); err != nil || len(chats) != 0 {
		t.Errorf("an empty inbox: %v %v", chats, err)
	}
	if bids, err := (&Client{s: answer{http.StatusOK, `{"bids":[]}`}}).Bids(ctx, "m1"); err != nil || len(bids.Bids) != 0 {
		t.Errorf("no bids: %v %v", bids, err)
	}
}

// A bid's or withdrawal's 2xx without success is unclear, not refused.
func TestAChangeWithoutSuccessIsUnclear(t *testing.T) {
	ctx := context.Background()
	for _, body := range []string{"", "{}"} {
		c := &Client{s: answer{http.StatusOK, body}}
		if err := c.PlaceBid(ctx, "m1", 2500); !errors.Is(err, ErrUnclear) {
			t.Errorf("bid %q: %v", body, err)
		}
		if err := c.DeleteBid(ctx, "bid-1"); !errors.Is(err, ErrUnclear) {
			t.Errorf("withdraw %q: %v", body, err)
		}
	}
}

// Only AWS WAF's answers stop the account: a JSON 403 is one call refused,
// a JSON 202 a success.
func TestOnlyTheWAFStops(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		header map[string]string
		want   error
	}{
		"WAF block":        {403, map[string]string{"Content-Type": "text/html"}, ErrBlocked},
		"WAF block header": {403, map[string]string{"X-Amzn-Waf-Action": "block"}, ErrBlocked},
		"WAF challenge":    {202, map[string]string{"X-Amzn-Waf-Action": "challenge"}, ErrChallenge},
		"WAF captcha":      {405, map[string]string{"X-Amzn-Waf-Action": "captcha"}, ErrChallenge},
		"an API 403":       {403, map[string]string{"Content-Type": "application/json"}, ErrRefused},
		"an API 405":       {405, map[string]string{"Content-Type": "application/json"}, ErrRefused},
		"an API 202":       {202, map[string]string{"Content-Type": "application/json"}, nil},
	} {
		resp := &http.Response{StatusCode: tc.status, Header: http.Header{}}
		for k, v := range tc.header {
			resp.Header.Set(k, v)
		}
		if err := classify(resp, []byte(`{}`), true); !errors.Is(err, tc.want) || tc.want == nil && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A session that sent nothing passes ErrUnavailable on, never as unclear.
func TestUnavailableIsNotUnclear(t *testing.T) {
	if _, err := NewClient(unavailable{}).Send(context.Background(), "c-1", "hoi"); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrUnclear) {
		t.Errorf("got %v", err)
	}
}

type unavailable struct{}

func (unavailable) Do(context.Context, *http.Request) (*http.Response, error) {
	return nil, ErrUnavailable
}

// Every request has its own deadline, also when the session's client has none.
func TestEveryRequestHasATimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	c := NewClient(Static(base, &http.Client{}))
	c.timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := c.Send(context.Background(), "c-1", "hoi"); !errors.Is(err, ErrUnclear) {
		t.Errorf("send: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	if NewClient(nil).timeout != RequestTimeout {
		t.Error("the default timeout")
	}
}

// The inbox is read a page at a time.
func TestConversationsPages(t *testing.T) {
	var offsets []float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			JSON struct {
				Limit, Offset float64
			} `json:"json"`
		}
		_ = json.Unmarshal([]byte(r.URL.Query().Get("input")), &in)
		offsets = append(offsets, in.JSON.Offset)
		n := 100
		if in.JSON.Offset >= 100 {
			n = 3
		}
		chats := make([]map[string]any, n)
		for i := range chats {
			chats[i] = map[string]any{"id": fmt.Sprint(int(in.JSON.Offset) + i), "adId": "m1"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"data": chats}})
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	chats, err := NewClient(Static(base, server.Client())).Conversations(context.Background())
	if err != nil || len(chats) != 103 || chats[102].ID != "102" || len(offsets) != 2 || offsets[1] != 100 {
		t.Fatalf("%d chats, offsets %v, %v", len(chats), offsets, err)
	}
}

// The site's own markAsRead is never called: reading a chat stays unseen.
func TestReadingNeverMarksRead(t *testing.T) {
	r, c := newReplay(t, "chat-messages")
	if _, err := c.Messages(context.Background(), "c-1"); err != nil {
		t.Fatal(err)
	}
	r.done()
}

// A session that answers ErrNeedsLogin itself passes it on as is.
type goneSession struct{}

func (goneSession) Do(context.Context, *http.Request) (*http.Response, error) {
	return nil, ErrNeedsLogin
}

func TestSessionErrorsPassThrough(t *testing.T) {
	c := NewClient(goneSession{})
	if _, err := c.Send(context.Background(), "c-1", "hoi"); !errors.Is(err, ErrNeedsLogin) || errors.Is(err, ErrUnclear) {
		t.Errorf("got %v", err)
	}
}
