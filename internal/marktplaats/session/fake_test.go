package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a Marktplaats that knows one session cookie, serves #73's recorded
// answers when it is missing, and records what reached it.
type fake struct {
	t *testing.T

	mu       sync.Mutex
	cookie   string // the session cookie's value; "" logs everyone out
	token    string // the CSRF token in the page
	rotate   bool   // set a new session cookie on every answer
	waf      bool   // answer everything with AWS WAF's block page
	blocked  bool   // answer everything with USER_BLOCKED
	stale    int    // refuse this many changes as if the token were stale
	refuse   string // refuse every change with a JSON 403 of this code
	seen     []seenRequest
	onSend   func() // called while a request is being answered
	rotation int
}

type seenRequest struct {
	method, path, cookie, xsrf, agent string
}

func newFake(t *testing.T) (*fake, *httptest.Server) {
	f := &fake{t: t, cookie: "s1", token: "tok-abcdefgh"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.seen = append(f.seen, seenRequest{r.Method, r.URL.Path, r.Header.Get("Cookie"), r.Header.Get("X-Mp-Xsrf"), r.Header.Get("User-Agent")})
	onSend := f.onSend
	f.mu.Unlock()
	if onSend != nil {
		onSend()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.waf:
		f.serveFixture(w, "error-waf-blocked")
		return
	case f.blocked:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"USER_BLOCKED","message":"USER_BLOCKED"}`))
		return
	}
	c, err := r.Cookie("mp_session")
	if f.cookie == "" || err != nil || c.Value != f.cookie {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v/api/"):
			f.serveFixture(w, "any-logged-out-bff")
		case strings.HasPrefix(r.URL.Path, "/messages/api/"), strings.HasPrefix(r.URL.Path, "/header/"):
			f.serveFixture(w, "any-logged-out-messages")
		default:
			f.serveFixture(w, "any-logged-out-page")
		}
		return
	}
	if f.rotate {
		f.rotation++
		f.cookie = fmt.Sprintf("s%d", f.rotation+1)
		http.SetCookie(w, &http.Cookie{Name: "mp_session", Value: f.cookie, Path: "/", HttpOnly: true})
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && f.refuse != "" && r.Header.Get("X-Mp-Xsrf") == f.token {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"code":%q}`, f.refuse)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if f.stale > 0 || r.Header.Get("X-Mp-Xsrf") != f.token {
			if f.stale > 0 {
				f.stale--
				f.token += "x"
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"INVALID_XSRF_TOKEN"}`))
			return
		}
	}
	switch r.URL.Path {
	case "/messages":
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<html><script>window.__CONFIG__ = {"xsrfToken":%q};</script></html>`, f.token)
	case "/header/messages/message-count":
		f.serveFixture(w, "inbox-unread-count")
	case "/v/api/place-bid":
		f.serveFixture(w, "bid-place")
	default:
		http.NotFound(w, r)
	}
}

// serveFixture answers with a testdata fixture's response.
func (f *fake) serveFixture(w http.ResponseWriter, name string) {
	raw, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		f.t.Error(err)
		return
	}
	var fx fixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		f.t.Error(err)
		return
	}
	for k, v := range fx.Response.Headers {
		if !strings.Contains(v, "<") {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(fx.Response.Status)
	var s string
	if json.Unmarshal(fx.Response.Body, &s) == nil {
		_, _ = w.Write([]byte(s))
	} else if string(fx.Response.Body) != "null" {
		_, _ = w.Write(fx.Response.Body)
	}
}

func (f *fake) requests() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.seen...)
}

// memStore is a Store in memory, with the versioned writes of the real one.
type memStore struct {
	mu   sync.Mutex
	rows map[string]*memRow
	// connects counts connects: versions and connections are never reused,
	// like the real store's.
	connects int64
	// locks holds each account's lock while a request runs.
	locks sync.Map
	// loadErr, when set, is what LoadSession returns.
	loadErr error
}

type memRow struct {
	rec      Record
	used     time.Time
	requests int // all requests counted
	day      time.Time
	today    int
	detail   string
}

func newMemStore() *memStore { return &memStore{rows: map[string]*memRow{}} }

func (s *memStore) connect(user string, st State, used time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connects++
	v := s.connects * 1000
	row := &memRow{used: used}
	if r, ok := s.rows[user]; ok {
		v = max(v, r.rec.Version+1)
		row.requests, row.day, row.today = r.requests, r.day, r.today
	}
	row.rec = Record{State: st, Status: StatusOK, Version: v, Connection: time.Unix(s.connects, 0)}
	s.rows[user] = row
}

func (s *memStore) row(user string) (memRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[user]
	if !ok {
		return memRow{}, false
	}
	out := *r
	out.rec.State.Cookies = append([]Cookie(nil), r.rec.State.Cookies...)
	return out, true
}

func (s *memStore) bump(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[user].rec.Version++
}

func (s *memStore) remove(user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, user)
}

func (s *memStore) LoadSession(_ context.Context, user string) (Record, error) {
	s.mu.Lock()
	loadErr := s.loadErr
	s.mu.Unlock()
	if loadErr != nil {
		return Record{}, loadErr
	}
	r, ok := s.row(user)
	if !ok {
		return Record{}, ErrNoSession
	}
	return r.rec, nil
}

func (s *memStore) SaveSession(_ context.Context, user string, version int64, st State, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[user]
	if !ok || r.rec.Version != version || !r.rec.Status.keepsSession() {
		return 0, ErrConflict
	}
	r.rec.State = State{Cookies: append([]Cookie(nil), st.Cookies...), UserAgent: st.UserAgent, XSRF: st.XSRF}
	r.rec.Version++
	r.used = now
	return r.rec.Version, nil
}

func (s *memStore) SaveSessionStatus(_ context.Context, user string, version int64, status Status, detail string, _ time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[user]
	if !ok || r.rec.Version != version {
		return 0, ErrConflict
	}
	r.rec.Status, r.detail = status, detail
	if !status.keepsSession() {
		r.rec.State = State{}
	}
	r.rec.Version++
	return r.rec.Version, nil
}

func (s *memStore) reserve(user string, connection time.Time, dayCap int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[user]
	if !ok || !r.rec.Connection.Equal(connection) || !r.rec.Status.keepsSession() {
		return ErrConflict
	}
	if day := Day(now); !r.day.Equal(day) {
		r.day, r.today = day, 0
	}
	if dayCap > 0 && r.today >= dayCap {
		return ErrDayCap
	}
	r.today++
	r.requests++
	return nil
}

func (s *memStore) LockSession(_ context.Context, user string) (Locked, error) {
	l, _ := s.locks.LoadOrStore(user, &sync.Mutex{})
	l.(*sync.Mutex).Lock()
	return &memLocked{s: s, user: user, unlock: l.(*sync.Mutex).Unlock}, nil
}

type memLocked struct {
	s      *memStore
	user   string
	unlock func()
}

func (l *memLocked) Load(ctx context.Context) (Record, error) { return l.s.LoadSession(ctx, l.user) }
func (l *memLocked) Save(ctx context.Context, version int64, st State, now time.Time) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return l.s.SaveSession(ctx, l.user, version, st, now)
}
func (l *memLocked) SaveStatus(ctx context.Context, version int64, status Status, detail string, now time.Time) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return l.s.SaveSessionStatus(ctx, l.user, version, status, detail, now)
}
func (l *memLocked) Reserve(_ context.Context, connection time.Time, dayCap int, now time.Time) error {
	return l.s.reserve(l.user, connection, dayCap, now)
}
func (l *memLocked) Unlock() { l.unlock() }

func (s *memStore) SessionsToKeepAlive(_ context.Context, before time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for user, r := range s.rows {
		if r.rec.Status == StatusOK && r.used.Before(before) {
			out = append(out, user)
		}
	}
	return out, nil
}

// testManager is a Manager on the fake with one connected account, "u1".
func testManager(t *testing.T) (*Manager, *fake, *memStore) {
	t.Helper()
	f, srv := newFake(t)
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	store := newMemStore()
	store.connect("u1", State{Cookies: []Cookie{{"mp_session", "s1"}, {"aws-waf-token", "w1"}}, UserAgent: "TestBrowser/1.0"}, time.Time{})
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	return &Manager{Base: base, Client: NewHTTPClient(nil), Store: store, Now: func() time.Time { return now }, Live: true}, f, store
}
