package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Record is an account's session as the store keeps it.
type Record struct {
	State   State
	Status  Status
	Version int64
	// Connection tells one connect from the next (its connected_at): a late
	// write of an old session never lands on a new one.
	Connection time.Time
}

// Store keeps the sessions, sealed.
type Store interface {
	// LoadSession returns ErrNoSession when the account has none; a row
	// without a sealed session has a status other than ok.
	LoadSession(ctx context.Context, userID string) (Record, error)
	// SessionsToKeepAlive lists usable sessions nothing used since before.
	SessionsToKeepAlive(ctx context.Context, before time.Time) ([]string, error)
	// LockSession holds the account's session for one request at a time,
	// across web copies, until Unlock. Everything a request reads and writes
	// goes through the Locked, on the lock's own connection.
	LockSession(ctx context.Context, userID string) (Locked, error)
}

// Locked is one account's session while a request holds it. Every write
// names the version or connection it read and changes nothing when another
// write came first or the session went (ErrConflict), so a late write can't
// bring back a disconnected session or land on a new one.
type Locked interface {
	// Load is LoadSession.
	Load(ctx context.Context) (Record, error)
	// Save stores the state after requests and returns the new version.
	Save(ctx context.Context, version int64, st State, now time.Time) (int64, error)
	// SaveStatus stores a new status and returns the new version;
	// needs_login and blocked drop the session.
	SaveStatus(ctx context.Context, version int64, status Status, detail string, now time.Time) (int64, error)
	// Reserve counts one request of the Dutch day before it goes out:
	// ErrDayCap when dayCap (0: none) is reached, ErrConflict when the
	// connection went or was replaced.
	Reserve(ctx context.Context, connection time.Time, dayCap int, now time.Time) error
	Unlock()
}

var (
	// ErrNoSession: the account has no session row.
	ErrNoSession = errors.New("marktplaats session: none")
	// ErrConflict: the row changed or went since it was read.
	ErrConflict = errors.New("marktplaats session: changed since it was read")
)

// Details stored with a status: short codes, never Marktplaats' own words.
const (
	DetailLoggedOut   = "logged_out"
	DetailUserBlocked = "user_blocked"
	DetailWAFBlocked  = "waf_blocked"
	DetailNoXSRF      = "no_xsrf_token"
	DetailChallenge   = "challenge"
	DetailRateLimited = "rate_limited"
	DetailUnreadable  = "unreadable"
)

// xsrfPage is the page whose HTML holds the CSRF token (__CONFIG__.xsrfToken).
// It needs a session, so a gone one redirects to the login.
const xsrfPage = "/messages"

var xsrfToken = regexp.MustCompile(`"xsrfToken"\s*:\s*"([A-Za-z0-9_\-.:+/=]{8,512})"`)

// peekLimit is how much of an error answer is read to classify it.
const peekLimit = 64 << 10

// storeTimeout bounds a store write after an answer came: it runs even when
// the caller's context ended, so the answer's cookies and stop are kept.
const storeTimeout = 10 * time.Second

// Manager hands out the sessions of the accounts and is their Sessions. A
// session sends one request at a time per account, so rotated cookies are
// stored in order.
type Manager struct {
	Base   *url.URL
	Client *http.Client
	Store  Store
	Now    func() time.Time
	// DayCap is the most requests an account's session sends a Dutch day,
	// keep-alives included; 0 is no cap. It sits next to the sender's
	// actions a day (buyer/sender Config.Requests).
	DayCap int
	// Pace, when set, waits for the account's turn before each HTTP request
	// (the CSRF page and a retry too) and is done when its answer is read:
	// the sender's Pacer.Turn. Without it requests aren't paced here.
	Pace func(ctx context.Context, userID string) (done func(), err error)
	// Live is MARKTPLAATS_SESSION_LIVE. Off (the zero value), no request
	// goes out: For, Do and the Keeper answer ErrOff, not sent.
	Live bool

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// NewHTTPClient is the client a Manager uses: it never follows a redirect
// (a login redirect is an answer), and it goes through proxy, or directly
// when proxy is nil, never through a proxy from the environment.
func NewHTTPClient(proxy *url.URL) *http.Client {
	t := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	if proxy != nil {
		t.Proxy = http.ProxyURL(proxy)
	}
	return &http.Client{
		Transport:     t,
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (m *Manager) now() time.Time { return clock(m.Now).now() }

func (m *Manager) lock(user string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.locks == nil {
		m.locks = map[string]*sync.Mutex{}
	}
	l, ok := m.locks[user]
	if !ok {
		l = &sync.Mutex{}
		m.locks[user] = l
	}
	return l
}

// For returns the account's session.
func (m *Manager) For(ctx context.Context, userID string) (Session, error) {
	if !m.Live {
		return nil, notSentErr(ErrOff)
	}
	rec, err := m.Store.LoadSession(ctx, userID)
	if errors.Is(err, ErrNoSession) {
		return nil, ErrNeedsLogin
	}
	if err != nil {
		return nil, err
	}
	if err := rec.Status.Err(); err != nil {
		return nil, err
	}
	return &userSession{m: m, user: userID}, nil
}

// SetStatus stores a status found outside Do. It retries once when another
// write came first, and leaves a session connected again meanwhile alone.
func (m *Manager) SetStatus(ctx context.Context, userID string, status Status, detail string) error {
	l := m.lock(userID)
	l.Lock()
	defer l.Unlock()
	locked, err := m.Store.LockSession(ctx, userID)
	if err != nil {
		return err
	}
	defer locked.Unlock()
	rec, err := locked.Load(ctx)
	if err != nil {
		return err
	}
	return m.setStatus(ctx, locked, &rec, status, detail)
}

func (m *Manager) setStatus(ctx context.Context, locked Locked, rec *Record, status Status, detail string) error {
	for try := 0; ; try++ {
		v, err := locked.SaveStatus(ctx, rec.Version, status, detail, m.now())
		if err == nil {
			rec.Version, rec.Status = v, status
			return nil
		}
		if !errors.Is(err, ErrConflict) || try > 0 {
			return err
		}
		fresh, err := locked.Load(ctx)
		if err != nil {
			return err
		}
		if !fresh.Connection.Equal(rec.Connection) {
			// Connected again meanwhile: the status was the old session's.
			return nil
		}
		*rec = fresh
	}
}

type userSession struct {
	m    *Manager
	user string
}

// round is one Do: what it changed in the session, so a write that loses to
// another can be applied again on top of it.
type round struct {
	rec      Record
	locked   Locked
	changes  []func(*State)
	requests int
	// sent: the request itself may have gone out (and wasn't refused).
	sent bool
}

func (r *round) change(f func(*State)) {
	f(&r.rec.State)
	r.changes = append(r.changes, f)
}

func (s *userSession) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	if _, err := onBase(ctx, s.m.Base, req); err != nil {
		return nil, notSentErr(err)
	}
	l := s.m.lock(s.user)
	l.Lock()
	defer l.Unlock()
	locked, err := s.m.Store.LockSession(ctx, s.user)
	if err != nil {
		return nil, notSentErr(err)
	}
	defer locked.Unlock()
	rec, err := locked.Load(ctx)
	if errors.Is(err, ErrNoSession) {
		return nil, ErrNeedsLogin
	}
	if err != nil {
		return nil, notSentErr(err)
	}
	if err := rec.Status.Err(); err != nil {
		return nil, err
	}
	r := &round{rec: rec, locked: locked}
	resp, status, detail, err := s.do(ctx, r, req)
	// From here the answers count: their cookies and a stop are stored even
	// when ctx ends now.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if saveErr := s.save(sctx, r); saveErr != nil {
		switch {
		case r.sent:
			// The request went out: its answer counts, even when the session's
			// update is lost (disconnected meanwhile, or the database failed).
			slog.Warn("marktplaats session: the answer came, the session's update was lost", "user", s.user, "error", errorKind(saveErr))
		case err != nil:
			return nil, notSentErr(err)
		case status == StatusOK:
			closeBody(resp)
			return nil, notSentErr(saveErr)
		}
		// A refusal that stops the session still does, below; setStatus
		// leaves a session connected again meanwhile alone.
	}
	if err != nil {
		if !r.sent {
			return nil, notSentErr(err)
		}
		return nil, err
	}
	if status != StatusOK {
		closeBody(resp)
		if err := s.m.setStatus(sctx, locked, &r.rec, status, detail); err != nil && !errors.Is(err, ErrNoSession) && !errors.Is(err, ErrConflict) {
			return nil, notSentErr(err)
		}
		return nil, status.Err()
	}
	return resp, nil
}

// errorKind names a store error for a log, without its words.
func errorKind(err error) string {
	switch {
	case errors.Is(err, ErrNeedsLogin):
		return "session gone"
	case errors.Is(err, ErrConflict):
		return "session replaced"
	}
	return "store error"
}

// do sends req, with a fresh CSRF token and one retry when a change is
// refused for a stale one. A status other than ok means the answer stops or
// holds the session; the request itself was then refused.
func (s *userSession) do(ctx context.Context, r *round, req *http.Request) (*http.Response, Status, string, error) {
	change := req.Method != http.MethodGet && req.Method != http.MethodHead
	if change && r.rec.State.XSRF == "" {
		if status, detail, err := s.refreshXSRF(ctx, r); err != nil || status != StatusOK {
			return nil, status, detail, err
		}
	}
	for try := 0; ; try++ {
		if try > 0 {
			if req.GetBody == nil && req.Body != nil && req.Body != http.NoBody {
				return nil, StatusOK, "", errors.New("marktplaats session: refused for a stale CSRF token, and the request body can't be sent again")
			}
			if req.GetBody != nil {
				body, err := req.GetBody()
				if err != nil {
					return nil, StatusOK, "", err
				}
				req = req.Clone(ctx)
				req.Body = body
			}
		}
		resp, err := s.send(ctx, r, req, change, true)
		if err != nil {
			return nil, StatusOK, "", err
		}
		status, detail := sessionStatus(resp)
		if status != StatusOK {
			r.sent = false // refused: nothing happened
			return resp, status, detail, nil
		}
		if !change || !staleToken(resp) {
			return resp, status, detail, nil
		}
		// Refused for a stale CSRF token: nothing happened.
		r.sent = false
		closeBody(resp)
		if try > 0 {
			return nil, StatusNeedsLogin, DetailNoXSRF, nil
		}
		if status, detail, err := s.refreshXSRF(ctx, r); err != nil || status != StatusOK {
			return nil, status, detail, err
		}
	}
}

// staleToken reports whether an answer refuses a change for its CSRF token:
// a JSON 403 whose code names the token. Any other 403 is the caller's.
func staleToken(resp *http.Response) bool {
	if resp.StatusCode != http.StatusForbidden || !isJSON(resp) {
		return false
	}
	code := strings.ToUpper(errorCode(resp))
	return strings.Contains(code, "XSRF") || strings.Contains(code, "CSRF")
}

// send makes one request on the session and takes in the cookies it sets.
// target marks the request itself, not the CSRF page. It waits its turn
// (Pace), and counts the request before it goes out: past the day cap it
// sends nothing.
func (s *userSession) send(ctx context.Context, r *round, req *http.Request, change, target bool) (*http.Response, error) {
	if !s.m.Live {
		return nil, notSentErr(ErrOff)
	}
	out, err := onBase(ctx, s.m.Base, req)
	if err != nil {
		return nil, err
	}
	done := func() {}
	if s.m.Pace != nil {
		if done, err = s.m.Pace(ctx, s.user); err != nil {
			return nil, err
		}
	}
	// After the wait: a stop meanwhile sends nothing (#83).
	if change {
		if err := CheckWrite(ctx); err != nil {
			done()
			return nil, err
		}
	}
	if err := r.locked.Reserve(ctx, r.rec.Connection, s.m.DayCap, s.m.now()); err != nil {
		done()
		if errors.Is(err, ErrConflict) {
			return nil, ErrNeedsLogin // this connection went
		}
		return nil, err
	}
	out.Header.Del("Cookie")
	out.Header.Del("X-Mp-Xsrf")
	if c := r.rec.State.header(); c != "" {
		out.Header.Set("Cookie", c)
	}
	if ua := r.rec.State.UserAgent; ua != "" {
		out.Header.Set("User-Agent", ua)
	}
	if change {
		out.Header.Set("X-Mp-Xsrf", r.rec.State.XSRF)
	}
	r.requests++
	if target {
		r.sent = true
	}
	resp, err := s.m.Client.Do(out)
	if err != nil {
		done()
		return nil, err
	}
	if resp.Body == nil {
		done()
	} else {
		resp.Body = &doneBody{ReadCloser: resp.Body, done: done}
	}
	now := s.m.now()
	for _, c := range resp.Cookies() {
		value := c.Value
		if c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(now)) {
			value = ""
		}
		name := c.Name
		r.change(func(st *State) { st.setCookie(name, value) })
	}
	if err := peek(resp); err != nil {
		closeBody(resp)
		return nil, err
	}
	return resp, nil
}

// doneBody calls done once, when the answer is closed.
type doneBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (b *doneBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.done)
	return err
}

// refreshXSRF reads the CSRF token from a page. Only an answer that stops the
// session stops it; any other failure (a 503, a page without the token) is an
// error to try again later, and keeps the session.
func (s *userSession) refreshXSRF(ctx context.Context, r *round) (Status, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, xsrfPage, nil)
	if err != nil {
		return StatusOK, "", err
	}
	resp, err := s.send(ctx, r, req, false, false)
	if err != nil {
		return StatusOK, "", err
	}
	defer closeBody(resp)
	if status, detail := sessionStatus(resp); status != StatusOK {
		return status, detail, nil
	}
	if resp.StatusCode != http.StatusOK {
		return StatusOK, "", fmt.Errorf("marktplaats session: the CSRF page answered %d", resp.StatusCode)
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return StatusOK, "", err
	}
	m := xsrfToken.FindSubmatch(page)
	if m == nil {
		return StatusOK, "", errors.New("marktplaats session: no CSRF token in the page")
	}
	token := string(m[1])
	r.change(func(st *State) { st.XSRF = token })
	return StatusOK, "", nil
}

// save stores the round's changes, applying them again on top of a write that
// came first. A session that went in between is not brought back.
func (s *userSession) save(ctx context.Context, r *round) error {
	if r.requests == 0 {
		return nil
	}
	for try := 0; ; try++ {
		v, err := r.locked.Save(ctx, r.rec.Version, r.rec.State, s.m.now())
		if err == nil {
			r.rec.Version = v
			return nil
		}
		if !errors.Is(err, ErrConflict) || try > 0 {
			return err
		}
		fresh, err := r.locked.Load(ctx)
		if errors.Is(err, ErrNoSession) {
			return ErrNeedsLogin
		}
		if err != nil {
			return err
		}
		if !fresh.Connection.Equal(r.rec.Connection) {
			// Connected again meanwhile: this round's cookies were the old
			// session's.
			return ErrConflict
		}
		if err := fresh.Status.Err(); err != nil && !fresh.Status.keepsSession() {
			return err
		}
		for _, f := range r.changes {
			f(&fresh.State)
		}
		r.rec = fresh
	}
}

// sessionStatus reads what an answer says about the session, the way #75's
// classify does: AWS WAF's challenge or block (x-amzn-waf-action, or an HTML
// answer where the APIs answer JSON), a login answer, a rate limit, or
// Marktplaats' USER_BLOCKED. Any other answer, a JSON or plain 403 too, is the
// caller's.
func sessionStatus(resp *http.Response) (Status, string) {
	code := resp.StatusCode
	waf := strings.ToLower(resp.Header.Get("X-Amzn-Waf-Action"))
	html := isHTML(resp)
	switch {
	case waf == "challenge" || waf == "captcha" || (code == http.StatusAccepted || code == http.StatusMethodNotAllowed) && html:
		return StatusChallenged, DetailChallenge
	case waf == "block" || code == http.StatusForbidden && html:
		return StatusBlocked, DetailWAFBlocked
	case code == http.StatusUnauthorized:
		return StatusNeedsLogin, DetailLoggedOut
	case code >= 300 && code < 400 && isLoginRedirect(resp.Header.Get("Location")):
		return StatusNeedsLogin, DetailLoggedOut
	case code == http.StatusTooManyRequests:
		return StatusRateLimited, DetailRateLimited
	}
	if code < 400 || !isJSON(resp) {
		return StatusOK, ""
	}
	switch errorCode(resp) {
	case "NO_ACCESS_TOKEN":
		return StatusNeedsLogin, DetailLoggedOut
	case "USER_BLOCKED":
		return StatusBlocked, DetailUserBlocked
	}
	return StatusOK, ""
}

// isLoginRedirect: pages send a gone session to the login page; nothing else
// here redirects without a place.
func isLoginRedirect(location string) bool {
	if location == "" {
		return true
	}
	u, err := url.Parse(location)
	if err != nil {
		return false
	}
	return strings.HasPrefix(u.Path, "/identity/")
}

func isJSON(resp *http.Response) bool {
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return err == nil && (media == "application/json" || strings.HasSuffix(media, "+json"))
}

func isHTML(resp *http.Response) bool {
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return err == nil && media == "text/html"
}

// peek reads an error answer's body (up to peekLimit) so classify can look at
// it, and puts it back for the caller.
func peek(resp *http.Response) error {
	if resp.StatusCode < 400 || resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, peekLimit))
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// errorCode is the "code" of a JSON error answer that peek read.
func errorCode(resp *http.Response) string {
	if resp.Body == nil {
		return ""
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var body struct {
		Code string `json:"code"`
	}
	if err != nil || json.Unmarshal(raw, &body) != nil {
		return ""
	}
	return body.Code
}

func closeBody(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, peekLimit))
		_ = resp.Body.Close()
	}
}
