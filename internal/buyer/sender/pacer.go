package sender

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/marktplaats/session"
)

// Pacer keeps one account's requests to Marktplaats apart, the sender's and
// the reader's together, every HTTP request on its own: one at a time, and at
// least Gap after the one before ended, like a person clicking. It sits on
// the account's Session, so a read of many pages is paced page by page.
type Pacer struct {
	Gap   time.Duration
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	mu    sync.Mutex
	turns map[string]*turn
}

// turn is one account's: a request holds busy while it runs.
type turn struct {
	busy chan struct{}
	last time.Time
}

func (p *Pacer) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// acquire waits for account's turn: the one before it done, and Gap after.
// It is ErrUnavailable when ctx ends first; nothing went out.
func (p *Pacer) acquire(ctx context.Context, account string) (*turn, error) {
	p.mu.Lock()
	if p.turns == nil {
		p.turns = map[string]*turn{}
	}
	t := p.turns[account]
	if t == nil {
		t = &turn{busy: make(chan struct{}, 1)}
		p.turns[account] = t
	}
	p.mu.Unlock()
	select {
	case t.busy <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %v", session.ErrUnavailable, ctx.Err())
	}
	sleep := Sleep
	if p.Sleep != nil {
		sleep = p.Sleep
	}
	if t.last.IsZero() {
		return t, nil
	}
	if err := sleep(ctx, t.last.Add(p.Gap).Sub(p.now())); err != nil {
		<-t.busy
		return nil, fmt.Errorf("%w: %v", session.ErrUnavailable, err)
	}
	return t, nil
}

func (p *Pacer) release(t *turn) {
	t.last = p.now()
	<-t.busy
}

// Turn waits for account's turn, as Session does for each request, and gives
// it back when done is called (once is enough; more are ignored). The
// session Manager takes its turns here (Manager.Pace), so the Pacer goes
// around requests and the session lock together.
func (p *Pacer) Turn(ctx context.Context, account string) (done func(), err error) {
	t, err := p.acquire(ctx, account)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { p.release(t) }) }, nil
}

// Session paces every request s sends for account.
func (p *Pacer) Session(s session.Session, account string) session.Session {
	return &pacedSession{s: s, p: p, account: account}
}

type pacedSession struct {
	s       session.Session
	p       *Pacer
	account string
}

// Do waits its turn, and holds it until the answer is read (its body closed).
func (w *pacedSession) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	t, err := w.p.acquire(ctx, w.account)
	if err != nil {
		return nil, err
	}
	// After the wait: a stop meanwhile sends nothing (#83).
	if session.Changes(req) {
		if err := session.CheckWrite(ctx); err != nil {
			w.p.release(t)
			return nil, err
		}
	}
	resp, err := w.s.Do(ctx, req)
	if err != nil || resp == nil || resp.Body == nil {
		w.p.release(t)
		return resp, err
	}
	resp.Body = &releasing{ReadCloser: resp.Body, done: func() { w.p.release(t) }}
	return resp, nil
}

type releasing struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (r *releasing) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.done)
	return err
}

// ReadGap is #73's least time between two requests of one account.
const ReadGap = 10 * time.Second

// FromEnv reads the pacing from the environment, with Defaults and ReadGap
// for what isn't set: BUYER_SEND_GAP (between an account's actions, at least
// 5s), BUYER_SEND_DAY_CAP (an account's actions a day, 1 to 1000),
// BUYER_SESSION_DAY_REQUESTS (an account's requests a day, 100 to 20000) and
// BUYER_READ_GAP (between an account's requests, at least 2s). See
// docs/OPERATIONS.md.
func FromEnv(getenv func(string) string) (Config, time.Duration, error) {
	c, read := Defaults, ReadGap
	duration := func(name string, least time.Duration, into *time.Duration) error {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d < least {
			return fmt.Errorf("%s must be a duration of at least %s, not %q", name, least, v)
		}
		*into = d
		return nil
	}
	if err := duration("BUYER_SEND_GAP", 5*time.Second, &c.Gap); err != nil {
		return c, read, err
	}
	if err := duration("BUYER_READ_GAP", 2*time.Second, &read); err != nil {
		return c, read, err
	}
	if v := strings.TrimSpace(getenv("BUYER_SEND_DAY_CAP")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return c, read, fmt.Errorf("BUYER_SEND_DAY_CAP must be 1 to 1000, not %q", v)
		}
		c.Day = n
	}
	if v := strings.TrimSpace(getenv("BUYER_SESSION_DAY_REQUESTS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 100 || n > 20000 {
			return c, read, fmt.Errorf("BUYER_SESSION_DAY_REQUESTS must be 100 to 20000, not %q", v)
		}
		c.Requests = n
	}
	return c, read, nil
}
