package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func get(t *testing.T, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func post(t *testing.T, path, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func do(t *testing.T, m *Manager, req *http.Request) (*http.Response, error) {
	t.Helper()
	s, err := m.For(context.Background(), "u1")
	if err != nil {
		return nil, err
	}
	resp, err := s.Do(context.Background(), req)
	if resp != nil {
		t.Cleanup(func() { _ = resp.Body.Close() })
	}
	return resp, err
}

func TestDoSendsTheSessionAndXSRFOnlyOnChanges(t *testing.T) {
	m, f, store := testManager(t)
	resp, err := do(t, m, get(t, "/header/messages/message-count"))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("read: %v, %v", resp, err)
	}
	resp, err = do(t, m, post(t, "/v/api/place-bid", `{"itemId":"m1","bidAmountCents":2500}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("change: %v, %v", resp, err)
	}
	seen := f.requests()
	if len(seen) != 3 {
		t.Fatalf("requests = %d, want the read, the page with the token, and the change", len(seen))
	}
	for _, r := range seen {
		if r.cookie != "mp_session=s1; aws-waf-token=w1" || r.agent != "TestBrowser/1.0" {
			t.Errorf("%s %s: cookie or User-Agent not sent", r.method, r.path)
		}
	}
	if seen[0].xsrf != "" || seen[1].path != "/messages" || seen[1].xsrf != "" {
		t.Errorf("a read sent a CSRF token, or the token wasn't read from the page first")
	}
	if seen[2].xsrf != "tok-abcdefgh" {
		t.Errorf("the change didn't send the page's CSRF token")
	}
	row, _ := store.row("u1")
	if row.requests != 3 || row.rec.State.XSRF != "tok-abcdefgh" {
		t.Errorf("requests counted = %d, token kept = %v", row.requests, row.rec.State.XSRF != "")
	}
}

func TestDoKeepsRotatedCookies(t *testing.T) {
	m, f, store := testManager(t)
	f.rotate = true
	for range 2 {
		if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
			t.Fatal(err)
		}
	}
	seen := f.requests()
	if seen[1].cookie != "mp_session=s2; aws-waf-token=w1" {
		t.Error("the second request didn't send the rotated cookie")
	}
	row, _ := store.row("u1")
	if got := row.rec.State.header(); got != "mp_session=s3; aws-waf-token=w1" {
		t.Error("the last rotated cookie wasn't stored")
	}
}

func TestDoRemovesExpiredCookies(t *testing.T) {
	m, _, store := testManager(t)
	m.Client.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		h.Add("Set-Cookie", "aws-waf-token=; Max-Age=0")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})
	if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
		t.Fatal(err)
	}
	row, _ := store.row("u1")
	if row.rec.State.header() != "mp_session=s1" {
		t.Error("an expired cookie was kept")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLoggedOutAnswersNeedALogin(t *testing.T) {
	for _, path := range []string{"/header/messages/message-count", "/v/api/bids/m1", "/messages", "/messages/api/rpc/conversations.getConversations"} {
		t.Run(path, func(t *testing.T) {
			m, f, store := testManager(t)
			f.cookie = ""
			resp, err := do(t, m, get(t, path))
			if !errors.Is(err, ErrNeedsLogin) || resp != nil {
				t.Fatalf("Do = %v, %v; want ErrNeedsLogin and no response", resp, err)
			}
			row, _ := store.row("u1")
			if row.rec.Status != StatusNeedsLogin || row.detail != DetailLoggedOut || len(row.rec.State.Cookies) != 0 {
				t.Errorf("status %s/%s, cookies kept: %v", row.rec.Status, row.detail, len(row.rec.State.Cookies) != 0)
			}
			if _, err := m.For(context.Background(), "u1"); !errors.Is(err, ErrNeedsLogin) {
				t.Errorf("For after logout = %v", err)
			}
		})
	}
}

func TestBlockedAnswers(t *testing.T) {
	for name, set := range map[string]func(*fake){
		"waf":          func(f *fake) { f.waf = true },
		"user blocked": func(f *fake) { f.blocked = true },
	} {
		t.Run(name, func(t *testing.T) {
			m, f, store := testManager(t)
			set(f)
			if _, err := do(t, m, get(t, "/header/messages/message-count")); !errors.Is(err, ErrBlocked) {
				t.Fatalf("Do = %v, want ErrBlocked", err)
			}
			row, _ := store.row("u1")
			if row.rec.Status != StatusBlocked || len(row.rec.State.Cookies) != 0 {
				t.Errorf("status %s, cookies kept: %v", row.rec.Status, len(row.rec.State.Cookies) != 0)
			}
		})
	}
}

func TestStaleXSRFIsRefreshedOnce(t *testing.T) {
	m, f, store := testManager(t)
	f.stale = 1
	resp, err := do(t, m, post(t, "/v/api/place-bid", `{"itemId":"m1"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("Do = %v, %v; want the retry to go through", resp, err)
	}
	var changes int
	for _, r := range f.requests() {
		if r.method == http.MethodPost {
			changes++
		}
	}
	if changes != 2 {
		t.Errorf("the change was sent %d times, want 2", changes)
	}
	if row, _ := store.row("u1"); row.rec.Status != StatusOK {
		t.Errorf("a stale token changed the status to %s", row.rec.Status)
	}
}

// The write check (#83) runs right before each change goes out, the CSRF
// retry included, and never for a read: a stop between the two sends nothing.
func TestWriteCheckBeforeEachChange(t *testing.T) {
	m, f, _ := testManager(t)
	f.stale = 1
	stop := errors.New("stopped")
	checks := 0
	ctx := WithWriteCheck(context.Background(), func(context.Context) error {
		if checks++; checks > 1 {
			return stop
		}
		return nil
	})
	s, err := m.For(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := s.Do(ctx, get(t, "/header/messages/message-count")); err != nil {
		t.Fatalf("a read: %v", err)
	} else {
		_ = resp.Body.Close()
	}
	resp, err := s.Do(ctx, post(t, "/v/api/place-bid", `{"itemId":"m1"}`))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, stop) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("the retry after a stop: %v", err)
	}
	changes := 0
	for _, r := range f.requests() {
		if r.method == http.MethodPost {
			changes++
		}
	}
	if changes != 1 || checks != 2 {
		t.Fatalf("%d changes sent, %d checks; want 1 and 2", changes, checks)
	}
}

func TestStaleXSRFTwiceNeedsALogin(t *testing.T) {
	m, f, _ := testManager(t)
	f.stale = 5
	if _, err := do(t, m, post(t, "/v/api/place-bid", `{}`)); !errors.Is(err, ErrNeedsLogin) {
		t.Fatalf("Do = %v, want ErrNeedsLogin", err)
	}
	var changes int
	for _, r := range f.requests() {
		if r.method == http.MethodPost {
			changes++
		}
	}
	if changes != 2 {
		t.Errorf("the change was sent %d times, want at most 2", changes)
	}
}

// A request answered after a disconnect keeps its answer (it happened), and
// doesn't bring the session back.
func TestDisconnectDuringDoLeavesNoRow(t *testing.T) {
	m, f, store := testManager(t)
	f.rotate = true
	f.onSend = func() { store.remove("u1") }
	if resp, err := do(t, m, get(t, "/header/messages/message-count")); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("Do = %v, want the answer", err)
	}
	if _, ok := store.row("u1"); ok {
		t.Error("a request that ended after the disconnect brought the session back")
	}
}

func TestAWriteInBetweenKeepsBoth(t *testing.T) {
	m, f, store := testManager(t)
	f.rotate = true
	before, _ := store.row("u1")
	f.onSend = func() { store.bump("u1") }
	if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
		t.Fatal(err)
	}
	row, _ := store.row("u1")
	if row.rec.State.header() != "mp_session=s2; aws-waf-token=w1" || row.rec.Version != before.rec.Version+2 {
		t.Errorf("the rotated cookie was lost after another write (version %d)", row.rec.Version)
	}
}

func TestDoOnlySendsToTheBase(t *testing.T) {
	m, f, _ := testManager(t)
	for _, u := range []string{"https://evil.example/steal", "//evil.example/steal"} {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := do(t, m, req); err == nil {
			t.Errorf("Do(%s) went through", u)
		}
	}
	if len(f.requests()) != 0 {
		t.Error("a request with its own host was sent")
	}
}

func TestForByStatus(t *testing.T) {
	m, _, store := testManager(t)
	if _, err := m.For(context.Background(), "nobody"); !errors.Is(err, ErrNeedsLogin) {
		t.Errorf("For without a session = %v", err)
	}
	for status, want := range map[Status]error{StatusBlocked: ErrBlocked, StatusChallenged: ErrChallenge, StatusRateLimited: ErrRateLimited, StatusOK: nil} {
		store.connect("u1", State{Cookies: []Cookie{{"mp_session", "s1"}}}, time.Time{})
		if err := m.SetStatus(context.Background(), "u1", status, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := m.For(context.Background(), "u1"); !errors.Is(err, want) && !(want == nil && err == nil) {
			t.Errorf("For on %s = %v, want %v", status, err, want)
		}
	}
}

func TestStateNeverPrints(t *testing.T) {
	st := State{Cookies: []Cookie{{"mp_session", "secret-cookie-1"}}, UserAgent: "UA", XSRF: "secret-token-1"}
	var logged bytes.Buffer
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("x", "state", st, "cookie", st.Cookies[0], "cookies", st.Cookies)
	asJSON, err := json.Marshal(map[string]any{"state": st, "cookies": st.Cookies})
	if err != nil {
		t.Fatal(err)
	}
	outs := []string{
		string(asJSON),
		fmt.Sprint(st), fmt.Sprintf("%v %+v %#v %s %q", st, st, st, st, st),
		fmt.Sprintf("%v %+v %#v", st.Cookies, st.Cookies[0], st.Cookies),
		fmt.Errorf("wrapped: %v", st).Error(), logged.String(),
	}
	for _, out := range outs {
		if strings.Contains(out, "secret") {
			t.Errorf("the session was printed: %d bytes", len(out))
		}
	}
	raw, err := st.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := UnmarshalState(raw)
	if err != nil || back.header() != st.header() || back.XSRF != st.XSRF || back.UserAgent != st.UserAgent {
		t.Error("Marshal and UnmarshalState don't round-trip")
	}
	if _, err := UnmarshalState([]byte(`{"cookies":"secret-cookie-1"`)); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("a broken stored session didn't fail, or its error repeats it")
	}
}

func TestKeeperKeepsDueSessionsAlive(t *testing.T) {
	m, f, store := testManager(t)
	store.connect("recent", State{Cookies: []Cookie{{"mp_session", "s1"}}}, m.now().Add(-time.Minute))
	locked := true
	k := &Keeper{Manager: m, Every: 30 * time.Minute, Jitter: 5 * time.Minute, Rand: func(n int64) int64 { return n - 1 },
		Lock: func(_ context.Context, fn func() error) (bool, error) {
			if !locked {
				return false, nil
			}
			return true, fn()
		}}
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	seen := f.requests()
	if len(seen) != 1 || seen[0].path != keepAlivePath || seen[0].cookie != "mp_session=s1; aws-waf-token=w1" {
		t.Fatalf("keep-alive sent %d requests, want one light read for the unused session only", len(seen))
	}
	if err := k.Once(context.Background()); err != nil || len(f.requests()) != 1 {
		t.Errorf("a session just kept alive was read again")
	}
	locked = false
	store.connect("u1", State{Cookies: []Cookie{{"mp_session", "s1"}}}, time.Time{})
	if err := k.Once(context.Background()); err != nil || len(f.requests()) != 1 {
		t.Errorf("keep-alive ran without the lock")
	}
}

func TestKeeperMarksAGoneSession(t *testing.T) {
	m, f, store := testManager(t)
	f.cookie = ""
	k := &Keeper{Manager: m, Every: 30 * time.Minute, Lock: func(_ context.Context, fn func() error) (bool, error) { return true, fn() }}
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if row, _ := store.row("u1"); row.rec.Status != StatusNeedsLogin {
		t.Errorf("status = %s, want needs_login", row.rec.Status)
	}
}

// The day cap counts every request of a Dutch day and sends nothing past it;
// the next day starts again.
func TestDoStopsAtTheDayCap(t *testing.T) {
	m, f, _ := testManager(t)
	now := time.Date(2026, 11, 18, 22, 30, 0, 0, time.UTC) // 23:30 in Amsterdam
	m.Now = func() time.Time { return now }
	m.DayCap = 2
	for range 2 {
		if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := do(t, m, get(t, "/header/messages/message-count")); !errors.Is(err, ErrDayCap) {
		t.Fatalf("third request = %v, want ErrDayCap", err)
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("sent %d requests, want 2", n)
	}
	now = now.Add(time.Hour) // 00:30 the next Dutch day
	if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
		t.Fatalf("next day: %v", err)
	}
}

// A change the session never sent is not unclear: the sender knows it didn't
// happen.
func TestClientPassesWhatWasNeverSent(t *testing.T) {
	m, f, _ := testManager(t)
	m.DayCap = 1
	s, err := m.For(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(s)
	if _, err := c.Unread(context.Background()); err != nil {
		t.Fatal(err)
	}
	err = c.PlaceBid(context.Background(), "m1", 2500)
	if !errors.Is(err, ErrDayCap) || errors.Is(err, ErrUnclear) {
		t.Errorf("a capped change = %v, want ErrDayCap and not unclear", err)
	}
	m.DayCap = 0
	if err := m.SetStatus(context.Background(), "u1", StatusChallenged, ""); err != nil {
		t.Fatal(err)
	}
	err = c.PlaceBid(context.Background(), "m1", 2500)
	if status, stop := Stops(err); !stop || status != "challenged" || errors.Is(err, ErrUnclear) {
		t.Errorf("a change on a held session = %v, want a stop as challenged", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Errorf("sent %d requests, want only the first read", n)
	}
}

// A reconnect while a request runs: the old round's cookies and its stop never
// land on the new session.
func TestAReconnectDuringDoKeepsTheNewSession(t *testing.T) {
	fresh := State{Cookies: []Cookie{{"mp_session", "new"}}, UserAgent: "TestBrowser/2.0"}
	t.Run("rotated cookies", func(t *testing.T) {
		m, f, store := testManager(t)
		f.rotate = true
		f.onSend = func() { store.connect("u1", fresh, time.Time{}) }
		if _, err := do(t, m, get(t, "/header/messages/message-count")); err != nil {
			t.Fatal(err)
		}
		row, _ := store.row("u1")
		if row.rec.State.header() != "mp_session=new" || row.rec.State.UserAgent != "TestBrowser/2.0" {
			t.Errorf("the old round's cookies landed on the new session")
		}
	})
	t.Run("a stop", func(t *testing.T) {
		m, f, store := testManager(t)
		f.onSend = func() {
			store.connect("u1", fresh, time.Time{})
			f.mu.Lock()
			f.cookie = "" // the old session is logged out
			f.mu.Unlock()
		}
		if _, err := do(t, m, get(t, "/header/messages/message-count")); !errors.Is(err, ErrNeedsLogin) {
			t.Fatalf("Do = %v, want ErrNeedsLogin for the old session", err)
		}
		row, _ := store.row("u1")
		if row.rec.Status != StatusOK || row.rec.State.header() != "mp_session=new" {
			t.Errorf("the old session's stop landed on the new one: %s", row.rec.Status)
		}
	})
}

// Disconnecting and connecting again never gives a version a late write still
// holds.
func TestAVersionIsNeverReused(t *testing.T) {
	_, _, store := testManager(t)
	old, _ := store.row("u1")
	store.remove("u1")
	store.connect("u1", State{Cookies: []Cookie{{"mp_session", "new"}}}, time.Time{})
	if _, err := store.SaveSession(context.Background(), "u1", old.rec.Version, old.rec.State, time.Now()); !errors.Is(err, ErrConflict) {
		t.Errorf("a write of the old session = %v, want ErrConflict", err)
	}
}

// What fails before the request goes out is never "maybe sent".
func TestWhatFailsBeforeSendingIsNotSent(t *testing.T) {
	t.Run("the store", func(t *testing.T) {
		m, f, store := testManager(t)
		s, err := m.For(context.Background(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		store.mu.Lock()
		store.loadErr = errors.New("database down")
		store.mu.Unlock()
		err = NewClient(s).PlaceBid(context.Background(), "m1", 2500)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrUnclear) || len(f.requests()) != 0 {
			t.Errorf("PlaceBid = %v, want not sent", err)
		}
	})
	t.Run("a body that can't be sent again", func(t *testing.T) {
		m, f, _ := testManager(t)
		f.stale = 1
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "/v/api/place-bid", io.NopCloser(strings.NewReader(`{}`)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := do(t, m, req); !errors.Is(err, ErrUnavailable) {
			t.Errorf("Do = %v, want not sent (the change was refused)", err)
		}
	})
	t.Run("the CSRF page", func(t *testing.T) {
		m, _, _ := testManager(t)
		m.Client = &http.Client{Transport: failOn{path: xsrfPage}}
		if _, err := do(t, m, post(t, "/v/api/place-bid", `{}`)); !errors.Is(err, ErrUnavailable) {
			t.Errorf("Do = %v, want not sent", err)
		}
	})
}

// failOn fails every request to path, as a network error would.
type failOn struct{ path string }

func (f failOn) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == f.path {
		return nil, errors.New("connection reset")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}, Request: req}, nil
}

// A 403 that isn't about the CSRF token is the caller's answer: sent once, and
// the session stays.
func TestAnOther403IsTheCallers(t *testing.T) {
	m, f, store := testManager(t)
	f.refuse = "BID_NOT_ALLOWED"
	resp, err := do(t, m, post(t, "/v/api/place-bid", `{}`))
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Do = %v, want the 403", err)
	}
	bids := 0
	for _, r := range f.requests() {
		if r.path == "/v/api/place-bid" {
			bids++
		}
	}
	row, _ := store.row("u1")
	if bids != 1 || row.rec.Status != StatusOK {
		t.Errorf("sent %d times, status %s; want once, ok", bids, row.rec.Status)
	}
}

// The day cap holds before every request of a Do, the CSRF page's included.
func TestTheDayCapHoldsWithinADo(t *testing.T) {
	m, f, _ := testManager(t)
	m.DayCap = 1
	if _, err := do(t, m, post(t, "/v/api/place-bid", `{}`)); !errors.Is(err, ErrDayCap) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Do = %v, want ErrDayCap, not sent", err)
	}
	if seen := f.requests(); len(seen) != 1 || seen[0].path != xsrfPage {
		t.Errorf("sent %d requests, want only the CSRF page", len(seen))
	}
}

func reply(status int, header http.Header, body string) http.RoundTripper {
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		h := http.Header{}
		for k, v := range header {
			h[k] = v
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
}

// Each stop is kept as its own status, also the ones that keep the session
// (challenged, rate_limited); an answer that is none of them is the caller's.
func TestStopsAreKeptByKind(t *testing.T) {
	html := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
	for name, c := range map[string]struct {
		rt     http.RoundTripper
		err    error
		status Status
		kept   bool
	}{
		"429":       {reply(http.StatusTooManyRequests, http.Header{"Content-Type": {"application/json"}}, `{}`), ErrRateLimited, StatusRateLimited, true},
		"challenge": {reply(http.StatusAccepted, http.Header{"X-Amzn-Waf-Action": {"challenge"}}, ``), ErrChallenge, StatusChallenged, true},
		"html 405":  {reply(http.StatusMethodNotAllowed, html, `<html>`), ErrChallenge, StatusChallenged, true},
		"html 403":  {reply(http.StatusForbidden, html, `<html>Forbidden</html>`), ErrBlocked, StatusBlocked, false},
		"waf block": {reply(http.StatusForbidden, http.Header{"X-Amzn-Waf-Action": {"block"}}, ``), ErrBlocked, StatusBlocked, false},
		"text 403":  {reply(http.StatusForbidden, http.Header{"Content-Type": {"text/plain"}}, `Forbidden`), nil, StatusOK, true},
		"proxy 503": {reply(http.StatusServiceUnavailable, html, `<html>`), nil, StatusOK, true},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, store := testManager(t)
			m.Client.Transport = c.rt
			resp, err := do(t, m, get(t, "/header/messages/message-count"))
			if c.err == nil {
				if err != nil || resp == nil {
					t.Fatalf("Do = %v, want the answer", err)
				}
			} else if !errors.Is(err, c.err) || resp != nil {
				t.Fatalf("Do = %v, want %v", err, c.err)
			}
			row, _ := store.row("u1")
			if row.rec.Status != c.status || (len(row.rec.State.Cookies) != 0) != c.kept {
				t.Errorf("status %s, cookies kept %v", row.rec.Status, len(row.rec.State.Cookies) != 0)
			}
			if c.err != nil {
				if _, err := m.For(context.Background(), "u1"); !errors.Is(err, c.err) {
					t.Errorf("For after the stop = %v", err)
				}
			}
		})
	}
}

// A caller that gives up once the answer is in still has the rotated cookie
// stored: the save doesn't use the caller's context.
func TestARotatedCookieIsKeptWhenTheCallerGivesUp(t *testing.T) {
	m, _, store := testManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Client.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		cancel()
		h := http.Header{}
		h.Add("Set-Cookie", "mp_session=s9; Path=/")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	})
	s, err := m.For(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := s.Do(ctx, get(t, "/header/messages/message-count")); err == nil {
		_ = resp.Body.Close()
	}
	row, _ := store.row("u1")
	if row.rec.State.header() != "mp_session=s9; aws-waf-token=w1" {
		t.Error("the rotated cookie was lost")
	}
}

// A CSRF page that can't be read (a 503, no token) is an error that keeps the
// session, not a logout.
func TestAnUnreadableCSRFPageKeepsTheSession(t *testing.T) {
	for name, rt := range map[string]http.RoundTripper{
		"503":      reply(http.StatusServiceUnavailable, http.Header{"Content-Type": {"text/html"}}, `<html>busy</html>`),
		"no token": reply(http.StatusOK, http.Header{"Content-Type": {"text/html"}}, `<html></html>`),
	} {
		t.Run(name, func(t *testing.T) {
			m, _, store := testManager(t)
			m.Client.Transport = rt
			if _, err := do(t, m, post(t, "/v/api/place-bid", `{}`)); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Do = %v, want not sent", err)
			}
			row, _ := store.row("u1")
			if row.rec.Status != StatusOK || len(row.rec.State.Cookies) != 2 {
				t.Errorf("status %s, cookies %d", row.rec.Status, len(row.rec.State.Cookies))
			}
		})
	}
}

// Every request takes a turn (Pace) and gives it back once its answer is read
// or it failed; each is counted before it goes, sent or not.
func TestEachRequestIsPacedAndCounted(t *testing.T) {
	m, _, store := testManager(t)
	var mu sync.Mutex
	turns, done := 0, 0
	m.Pace = func(context.Context, string) (func(), error) {
		mu.Lock()
		defer mu.Unlock()
		turns++
		return func() { mu.Lock(); done++; mu.Unlock() }, nil
	}
	resp, err := do(t, m, post(t, "/v/api/place-bid", `{"itemId":"m1"}`))
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if turns != 2 || done != 1 {
		t.Errorf("before the body is closed: %d turns, %d done; want 2, 1", turns, done)
	}
	mu.Unlock()
	_ = resp.Body.Close()
	mu.Lock()
	if done != 2 {
		t.Errorf("after: %d done", done)
	}
	mu.Unlock()

	m.Client = &http.Client{Transport: failOn{path: "/header/messages/message-count"}}
	if _, err := do(t, m, get(t, "/header/messages/message-count")); err == nil {
		t.Fatal("the request failed")
	}
	row, _ := store.row("u1")
	mu.Lock()
	defer mu.Unlock()
	if row.today != 3 || turns != 3 || done != 3 {
		t.Errorf("counted %d, %d turns, %d done; want 3 each", row.today, turns, done)
	}
}

// A turn that can't be had sends nothing.
func TestNoTurnSendsNothing(t *testing.T) {
	m, f, _ := testManager(t)
	m.Pace = func(context.Context, string) (func(), error) { return nil, fmt.Errorf("%w: paced", ErrUnavailable) }
	if _, err := do(t, m, get(t, "/header/messages/message-count")); !errors.Is(err, ErrUnavailable) || len(f.requests()) != 0 {
		t.Errorf("Do = %v, sent %d", err, len(f.requests()))
	}
}

// Off (MARKTPLAATS_SESSION_LIVE unset or false), nothing goes to Marktplaats:
// no request, no keep-alive, and the session is left as it is.
func TestOffSendsNothing(t *testing.T) {
	m, f, store := testManager(t)
	live, err := m.For(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	m.Live = false
	if _, err := m.For(context.Background(), "u1"); !errors.Is(err, ErrOff) || !errors.Is(err, ErrUnavailable) {
		t.Errorf("For = %v, want ErrOff, not sent", err)
	}
	if _, err := live.Do(context.Background(), get(t, "/header/messages/message-count")); !errors.Is(err, ErrOff) {
		t.Errorf("Do on a session from before = %v, want ErrOff", err)
	}
	k := &Keeper{Manager: m, Every: time.Minute, Lock: func(_ context.Context, fn func() error) (bool, error) { return true, fn() }}
	if err := k.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	row, _ := store.row("u1")
	if n := len(f.requests()); n != 0 || row.today != 0 || row.rec.Status != StatusOK {
		t.Errorf("off: %d requests, %d counted, status %s", n, row.today, row.rec.Status)
	}
}

func TestLiveFromEnv(t *testing.T) {
	for v, want := range map[string]bool{"": false, "false": false, "0": false, "true": true, " TRUE ": true, "1": true} {
		if got, err := LiveFromEnv(func(string) string { return v }); err != nil || got != want {
			t.Errorf("%q: %v, %v", v, got, err)
		}
	}
	if _, err := LiveFromEnv(func(string) string { return "yes" }); err == nil {
		t.Error("an unreadable value passed")
	}
}
