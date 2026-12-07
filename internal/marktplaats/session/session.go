package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the request cap's days are Dutch days on any server
)

// Session sends requests to Marktplaats as the signed-in user of one account.
type Session interface {
	// Do sends req. req.URL holds only a path and a query; Do adds the base
	// URL (the real site or a fake), the cookies, the User-Agent, and
	// x-mp-xsrf on anything but GET and HEAD. It keeps the cookies Marktplaats
	// rotates. A session that is gone returns ErrNeedsLogin, a blocked one
	// ErrBlocked, one that sent nothing ErrUnavailable, and in those cases no
	// response.
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// Sessions finds the session of an account (a user ID of this app).
type Sessions interface {
	// For returns ErrNeedsLogin when the account has no session, and the
	// status's error when it isn't usable.
	For(ctx context.Context, userID string) (Session, error)
}

var (
	// ErrNeedsLogin: the account has no usable session; the user connects a
	// new one.
	ErrNeedsLogin = errors.New("marktplaats session: needs a new login")
	// ErrBlocked: Marktplaats blocked the account or the address.
	ErrBlocked = errors.New("marktplaats session: blocked")
	// ErrDayCap: the account's session sent its most requests for the day
	// (Manager.DayCap); nothing was sent. It is a wait, not a stop.
	ErrDayCap = errors.New("marktplaats session: the day's requests are used up")
	// ErrUnavailable: the request didn't go out (the session is busy or being
	// reconnected, its turn didn't come, it couldn't be read); safe to try
	// again later.
	ErrUnavailable = errors.New("marktplaats: the session can't send now")
	// ErrOff: MARKTPLAATS_SESSION_LIVE is off; no session is connected or
	// used, and nothing goes to Marktplaats.
	ErrOff = errors.New("marktplaats session: switched off (MARKTPLAATS_SESSION_LIVE)")
)

// LiveFromEnv reads MARKTPLAATS_SESSION_LIVE: off unless it is true. While
// it is off no session is connected, kept alive or used.
func LiveFromEnv(getenv func(string) string) (bool, error) {
	v := strings.TrimSpace(getenv("MARKTPLAATS_SESSION_LIVE"))
	if v == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("MARKTPLAATS_SESSION_LIVE must be true or false, not %q", v)
	}
	return on, nil
}

// notSentErr marks err as met before the request went out.
func notSentErr(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}

// Status is the state of an account's session, as marktplaats_sessions
// stores it.
type Status string

const (
	StatusOK          Status = "ok"
	StatusNeedsLogin  Status = "needs_login"
	StatusBlocked     Status = "blocked"
	StatusChallenged  Status = "challenged"
	StatusRateLimited Status = "rate_limited"
)

// Valid reports whether s is one of the statuses.
func (s Status) Valid() bool {
	switch s {
	case StatusOK, StatusNeedsLogin, StatusBlocked, StatusChallenged, StatusRateLimited:
		return true
	}
	return false
}

// Err is the error a request gets on a session with this status, nil when it
// is usable.
func (s Status) Err() error {
	switch s {
	case StatusOK:
		return nil
	case StatusBlocked:
		return ErrBlocked
	case StatusChallenged:
		return ErrChallenge
	case StatusRateLimited:
		return ErrRateLimited
	}
	return ErrNeedsLogin
}

// keepsSession reports whether a session with this status is kept: a gone or
// blocked one is dropped.
func (s Status) keepsSession() bool {
	return s != StatusNeedsLogin && s != StatusBlocked
}

// State is what a session is made of. It is sealed with the app key and
// never logged: every way of printing it, JSON included, prints "[sealed]".
// Marshal and UnmarshalState are the only way in and out of its stored form.
type State struct {
	Cookies   []Cookie
	UserAgent string
	XSRF      string
}

// Cookie is one session cookie.
type Cookie struct {
	Name  string
	Value string
}

const sealedText = "[sealed]"

func (State) String() string                { return sealedText }
func (State) GoString() string              { return sealedText }
func (State) LogValue() slog.Value          { return slog.StringValue(sealedText) }
func (State) Format(f fmt.State, _ rune)    { _, _ = f.Write([]byte(sealedText)) }
func (State) MarshalJSON() ([]byte, error)  { return json.Marshal(sealedText) }
func (Cookie) String() string               { return sealedText }
func (Cookie) GoString() string             { return sealedText }
func (Cookie) LogValue() slog.Value         { return slog.StringValue(sealedText) }
func (Cookie) Format(f fmt.State, _ rune)   { _, _ = f.Write([]byte(sealedText)) }
func (Cookie) MarshalJSON() ([]byte, error) { return json.Marshal(sealedText) }

// stored is the form of a State that gets sealed.
type stored struct {
	Cookies   []storedCookie `json:"cookies"`
	UserAgent string         `json:"user_agent,omitempty"`
	XSRF      string         `json:"xsrf,omitempty"`
}

type storedCookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Marshal is the form of st to seal.
func (s State) Marshal() ([]byte, error) {
	out := stored{Cookies: make([]storedCookie, len(s.Cookies)), UserAgent: s.UserAgent, XSRF: s.XSRF}
	for i, c := range s.Cookies {
		out.Cookies[i] = storedCookie(c)
	}
	return json.Marshal(out)
}

// UnmarshalState reads what Marshal made. Its error never holds the input.
func UnmarshalState(raw []byte) (State, error) {
	var in stored
	if err := json.Unmarshal(raw, &in); err != nil {
		return State{}, errors.New("marktplaats session: the stored session doesn't read")
	}
	out := State{Cookies: make([]Cookie, len(in.Cookies)), UserAgent: in.UserAgent, XSRF: in.XSRF}
	for i, c := range in.Cookies {
		out.Cookies[i] = Cookie(c)
	}
	return out, nil
}

// header is the Cookie header for the session.
func (s State) header() string {
	out := make([]byte, 0, 64*len(s.Cookies))
	for i, c := range s.Cookies {
		if i > 0 {
			out = append(out, "; "...)
		}
		out = append(out, c.Name...)
		out = append(out, '=')
		out = append(out, c.Value...)
	}
	return string(out)
}

// setCookie sets or, with an empty value, removes a cookie.
func (s *State) setCookie(name, value string) {
	for i, c := range s.Cookies {
		if c.Name == name {
			if value == "" {
				s.Cookies = append(s.Cookies[:i:i], s.Cookies[i+1:]...)
			} else {
				s.Cookies[i].Value = value
			}
			return
		}
	}
	if value != "" {
		s.Cookies = append(s.Cookies, Cookie{Name: name, Value: value})
	}
}

// Static returns a Session without cookies that sends to base, for tests
// against a fake server.
func Static(base *url.URL, client *http.Client) Session {
	if client == nil {
		client = http.DefaultClient
	}
	return staticSession{base: base, client: client}
}

type staticSession struct {
	base   *url.URL
	client *http.Client
}

func (s staticSession) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	out, err := onBase(ctx, s.base, req)
	if err != nil {
		return nil, err
	}
	if Changes(req) {
		if err := CheckWrite(ctx); err != nil {
			return nil, err
		}
	}
	return s.client.Do(out)
}

// onBase is req for ctx with its path on base. It refuses a request that
// names a host itself, so a session's cookies only go to base.
func onBase(ctx context.Context, base *url.URL, req *http.Request) (*http.Request, error) {
	if req.URL == nil || req.URL.IsAbs() || req.URL.Host != "" {
		return nil, errors.New("marktplaats session: a request URL must be a path only")
	}
	out := req.Clone(ctx)
	u := *base
	u.Path = req.URL.Path
	u.RawPath = req.URL.RawPath
	u.RawQuery = req.URL.RawQuery
	out.URL = &u
	out.Host = ""
	return out, nil
}

var amsterdam = func() *time.Location {
	l, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		panic(err) // time/tzdata is embedded
	}
	return l
}()

// Day is the Dutch day of t, as midnight UTC of that date: the day the
// request cap counts in.
func Day(t time.Time) time.Time {
	d := t.In(amsterdam)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

// NextDay is when the Dutch day after t's starts.
func NextDay(t time.Time) time.Time {
	d := t.In(amsterdam)
	return time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, amsterdam)
}

// now is time.Now unless a test sets it.
type clock func() time.Time

func (c clock) now() time.Time {
	if c == nil {
		return time.Now()
	}
	return c()
}
