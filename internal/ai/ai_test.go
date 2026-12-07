package ai

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestConfigDefaults(t *testing.T) {
	// Compose passes unset settings as empty: they mean the default, never 0.
	c, err := ConfigFromEnv(env(map[string]string{"AI_PRICES": "", "AI_DAILY_BUDGET_USD": " ", "AI_BASE_URL": ""}))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != DefaultBaseURL || c.ScamBudget != 1_000_000 || c.Prices["gpt-6-luna"] != (Price{0.10, 0.50}) || len(c.Prices) != 1 {
		t.Fatalf("%+v", c)
	}
	c, err = ConfigFromEnv(env(map[string]string{"AI_PRICES": "gpt-6-luna=0.10/0.50; gpt-7-mini = 0.25/2", "AI_DAILY_BUDGET_USD": "1.15", "AI_BASE_URL": "https://gateway.example.com/v1/"}))
	if err != nil || c.ScamBudget != 1_150_000 || c.Prices["gpt-7-mini"] != (Price{0.25, 2}) || c.BaseURL != "https://gateway.example.com/v1" {
		t.Fatalf("%+v %v", c, err)
	}
}

// A typo must never make calls free or the budget endless: it stops the start.
func TestConfigRefusesWhatIsNotValid(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"zero budget":          {"AI_DAILY_BUDGET_USD": "0"},
		"negative budget":      {"AI_DAILY_BUDGET_USD": "-1"},
		"budget NaN":           {"AI_DAILY_BUDGET_USD": "NaN"},
		"budget Inf":           {"AI_DAILY_BUDGET_USD": "+Inf"},
		"budget in euros":      {"AI_DAILY_BUDGET_USD": "€1"},
		"budget with a comma":  {"AI_DAILY_BUDGET_USD": "1,00"},
		"tiny budget":          {"AI_DAILY_BUDGET_USD": "0.0000001"},
		"zero price":           {"AI_PRICES": "gpt-6-luna=0/0.50"},
		"negative price":       {"AI_PRICES": "gpt-6-luna=0.10/-0.50"},
		"NaN price":            {"AI_PRICES": "gpt-6-luna=NaN/0.50"},
		"one price":            {"AI_PRICES": "gpt-6-luna=0.10"},
		"no model":             {"AI_PRICES": "=0.10/0.50"},
		"model twice":          {"AI_PRICES": "a=1/1;a=2/2"},
		"only separators":      {"AI_PRICES": ";;"},
		"http elsewhere":       {"AI_BASE_URL": "http://api.openai.com/v1"},
		"no scheme":            {"AI_BASE_URL": "api.openai.com/v1"},
		"credentials in a URL": {"AI_BASE_URL": "https://user:pass@api.openai.com/v1"},
		"absurd price":         {"AI_PRICES": "gpt-6-luna=5e13/0.50"},
		"a bare question mark": {"AI_BASE_URL": "https://api.openai.com/v1?"},
		"absurd budget":        {"AI_DAILY_BUDGET_USD": "1e9"},
	} {
		if _, err := ConfigFromEnv(env(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, local := range []string{"http://localhost:8099/v1", "http://127.0.0.1:1234"} {
		if _, err := ParseBaseURL(local); err != nil {
			t.Errorf("%s: %v", local, err)
		}
	}
}

func TestPriceAndClock(t *testing.T) {
	p := Price{InputPerM: 0.10, OutputPerM: 0.50}
	if got := p.MicroUSD(4000, 2000); got != 1400 { // $0.0004 + $0.001
		t.Fatal(got)
	}
	if got := p.MicroUSD(1, 0); got != 1 { // rounded up
		t.Fatal(got)
	}
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	late := time.Date(2026, 11, 17, 23, 30, 0, 0, amsterdam) // 22:30 UTC
	if d := Day(late); d != time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC) {
		t.Fatal(d)
	}
	if d := Day(late.Add(time.Hour)); d != time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC) {
		t.Fatal(d)
	}
	if m := NextMidnight(late); !m.Equal(time.Date(2026, 11, 18, 0, 0, 0, 0, amsterdam)) {
		t.Fatal(m)
	}
	// Across the clock change, midnight is still midnight.
	if m := NextMidnight(time.Date(2026, 3, 28, 12, 0, 0, 0, amsterdam)); m.In(amsterdam).Hour() != 0 || m.In(amsterdam).Day() != 29 {
		t.Fatal(m)
	}
	if s := MonthStart(late); s != time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatal(s)
	}
	// A token per byte, room for the framing, and the most a photo can be.
	if e := EstimateTokens(strings.Repeat("a", 3000), 2); e != 3000+500+2*photoTokens {
		t.Fatal(e)
	}
}

// memUsage is a UsageStore in memory, for the client tests.
type memUsage struct {
	mu   sync.Mutex
	days map[string]*Usage
}

func (m *memUsage) row(purpose string, day time.Time) *Usage {
	if m.days == nil {
		m.days = map[string]*Usage{}
	}
	key := purpose + day.Format(time.DateOnly)
	if m.days[key] == nil {
		m.days[key] = &Usage{}
	}
	return m.days[key]
}

func (m *memUsage) ReserveAI(_ context.Context, purpose string, day time.Time, amount, budget int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.row(purpose, day)
	if u.Cost+u.Reserved+amount > budget {
		return false, nil
	}
	u.Reserved += amount
	return true, nil
}

func (m *memUsage) SettleAI(_ context.Context, s Settlement) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.row(s.Purpose, s.Day)
	u.Reserved = max(u.Reserved-s.Reserved, 0)
	u.Cost += s.Cost
	u.Calls += s.Calls
	u.InputTokens += s.InputTokens
	u.OutputTokens += s.OutputTokens
	return nil
}

func (m *memUsage) AIUsage(_ context.Context, purpose string, first, last time.Time) (Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out Usage
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		u := m.row(purpose, d)
		out.Calls += u.Calls
		out.Cost += u.Cost
		out.Reserved += u.Reserved
		out.InputTokens += u.InputTokens
		out.OutputTokens += u.OutputTokens
	}
	return out, nil
}

type staticKey string

func (k staticKey) AIKey(context.Context) (string, error) {
	if k == "" {
		return "", ErrNoKey
	}
	return string(k), nil
}

const testKey = "sk-proj-TEST_KEY_abcdefghijklmnop"

func testClient(t *testing.T, handler http.HandlerFunc) (*Client, *Budget, *memUsage) {
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	usage := &memUsage{}
	c := &Client{Base: server.URL, Keys: staticKey(testKey), Prices: map[string]Price{"m": {1, 1}}, RetryWait: time.Millisecond}
	return c, &Budget{Purpose: PurposeScam, Daily: 1_000_000, Store: usage}, usage
}

func TestRunErrorsCarryNoMessage(t *testing.T) {
	c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		io.WriteString(w, `{"error":{"message":"Incorrect API key provided: `+testKey[:10]+`****mnop.","type":"invalid_request_error","code":"invalid_api_key"}}`)
	})
	_, err := c.Run(t.Context(), b, Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 10, InputTokens: 10})
	var apiErr *APIError
	if !errors.Is(err, ErrBadKey) || !errors.As(err, &apiErr) || apiErr.Code != "invalid_api_key" || err.Error() != "OpenAI HTTP 401 (invalid_api_key)" {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), "mnop") || strings.Contains(err.Error(), "Incorrect") {
		t.Fatal(err)
	}
	if u, _ := usage.AIUsage(t.Context(), PurposeScam, Day(time.Now()), Day(time.Now())); u != (Usage{}) {
		t.Fatalf("a refused request was counted: %+v", u)
	}
}

func TestRunNeedsAPriceAndAKey(t *testing.T) {
	calls := 0
	c, b, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) { calls++ })
	if _, err := c.Run(t.Context(), b, Request{Model: "other"}); err == nil || calls != 0 {
		t.Fatal("an unpriced model went out", err)
	}
	c.Keys = staticKey("")
	if _, err := c.Run(t.Context(), b, Request{Model: "m"}); !errors.Is(err, ErrNoKey) || calls != 0 {
		t.Fatal(err)
	}
}

func TestErrorCodesAreKeptOnlyWhenPlain(t *testing.T) {
	e := apiError(429, []byte(`{"error":{"code":"sk-proj-abc def","type":"insufficient_quota"}}`))
	if e.Code != "" || e.Type != "insufficient_quota" || !errors.Is(e, ErrSpendLimit) {
		t.Fatalf("%+v", e)
	}
	if e := apiError(500, []byte("<html>")); e.Error() != "OpenAI HTTP 500" {
		t.Fatal(e)
	}
	if e := apiError(429, []byte(`{"error":{"code":"rate_limit_exceeded"}}`)); !errors.Is(e, ErrRateLimited) || errors.Is(e, ErrSpendLimit) {
		t.Fatal(e)
	}
}

func TestCheckKey(t *testing.T) {
	var path, auth string
	c, _, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		if strings.HasSuffix(path, "/gone") {
			w.WriteHeader(404)
			return
		}
	})
	if err := c.CheckKey(t.Context(), testKey, "gpt-6-luna"); err != nil || path != "/models/gpt-6-luna" || auth != "Bearer "+testKey {
		t.Fatal(err, path, auth)
	}
	var apiErr *APIError
	if err := c.CheckKey(t.Context(), testKey, "gone"); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Fatal(err)
	}
}

func usageToday(t *testing.T, u *memUsage) Usage {
	t.Helper()
	got, _ := u.AIUsage(t.Context(), PurposeScam, Day(time.Now()), Day(time.Now()))
	return got
}

// A 200 without usage can't say what it cost: the whole reservation counts.
func TestAnAnswerWithoutUsageIsCharged(t *testing.T) {
	c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"completed","output":[]}`)
	})
	req := Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50}
	if _, err := c.Run(t.Context(), b, req); err == nil {
		t.Fatal("no error")
	}
	if u := usageToday(t, usage); u != (Usage{Calls: 1, Cost: Price{1, 1}.MicroUSD(50, 100)}) {
		t.Fatalf("%+v", u)
	}
}

// A dropped connection may have been billed: that attempt is charged in full,
// once, and the retry reserves again and settles its own usage.
func TestADroppedConnectionIsChargedOnceAndRetried(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		first := attempts == 1
		mu.Unlock()
		if first {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		io.WriteString(w, `{"status":"completed","output":[],"usage":{"input_tokens":40,"output_tokens":30}}`)
	})
	req := Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50}
	if _, err := c.Run(t.Context(), b, req); err != nil {
		t.Fatal(err)
	}
	reservation := Price{1, 1}.MicroUSD(50, 100)
	if u := usageToday(t, usage); attempts != 2 || u != (Usage{Calls: 2, InputTokens: 40, OutputTokens: 30, Cost: reservation + 70}) {
		t.Fatalf("%d attempts, %+v", attempts, u)
	}
}

// Two dropped connections: two charges, then the error, nothing left reserved.
func TestTwoDroppedConnectionsStop(t *testing.T) {
	c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			conn.Close()
		}
	})
	req := Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50}
	_, err := c.Run(t.Context(), b, req)
	if !errors.Is(err, errDropped) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatal(err)
	}
	charge := Price{1, 1}.MicroUSD(50, 100)
	if u := usageToday(t, usage); u.Calls != 2 || u.Reserved != 0 || u.Cost != 2*charge {
		t.Fatalf("%+v", u)
	}
}

func TestSafeWordRefusesKeys(t *testing.T) {
	for _, s := range []string{"sk-proj-ABCD1234", "SK-abc", "sk-admin-x", "has space", strings.Repeat("a", 65)} {
		if got := safeWord(s); got != "" {
			t.Errorf("safeWord(%q) = %q", s, got)
		}
	}
	for _, s := range []string{"invalid_api_key", "insufficient_quota", "rate_limit_exceeded", "server_error"} {
		if got := safeWord(s); got != s {
			t.Errorf("safeWord(%q) = %q", s, got)
		}
	}
}

// EU data residency costs 10% more per token: the budget counts it.
func TestTheEUEndpointCostsMore(t *testing.T) {
	c, err := ConfigFromEnv(env(map[string]string{"AI_BASE_URL": "https://eu.api.openai.com/v1"}))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Prices["gpt-6-luna"]; math.Abs(p.InputPerM-0.11) > 1e-9 || math.Abs(p.OutputPerM-0.55) > 1e-9 {
		t.Fatalf("%+v", p)
	}
	if c, _ := ConfigFromEnv(env(map[string]string{})); c.Prices["gpt-6-luna"] != (Price{0.10, 0.50}) {
		t.Fatal(c.Prices)
	}
}

// No redirect is followed: it would carry the key elsewhere, maybe over http,
// and repeat the POST under one reservation. The outcome is unknown, so the
// reservation counts.
func TestRedirectsAreNotFollowed(t *testing.T) {
	var mu sync.Mutex
	reached := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached++
		mu.Unlock()
		io.WriteString(w, `{"status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer target.Close()
	c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	req := Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50}
	if _, err := c.Run(t.Context(), b, req); err == nil {
		t.Fatal("a redirect was an answer")
	}
	if err := c.CheckKey(t.Context(), testKey, "m"); err == nil {
		t.Fatal("a redirected key check passed")
	}
	if reached != 0 {
		t.Fatalf("the redirect target got %d requests", reached)
	}
	if u := usageToday(t, usage); u.Reserved != 0 || u.Calls != 1 || u.Cost != (Price{1, 1}).MicroUSD(50, 100) {
		t.Fatalf("%+v", u)
	}
}

// Only a request OpenAI surely didn't run costs nothing; any other answer but
// a usable 200 counts the reservation.
func TestWhatEachAnswerCosts(t *testing.T) {
	reservation := (Price{1, 1}).MicroUSD(50, 100)
	for _, tc := range []struct {
		name   string
		status int
		body   string
		cost   int64
		badKey bool
	}{
		{"no Responses permission", 403, `{"error":{"type":"invalid_request_error"}}`, 0, true},
		{"model gone", 404, `{"error":{"code":"model_not_found"}}`, 0, true},
		{"bad request", 400, `{"error":{"code":"invalid_value"}}`, 0, false},
		{"accepted", 202, ``, reservation, false},
		{"timed out", 408, ``, reservation, false},
		{"empty usage", 200, `{"status":"completed","usage":{}}`, reservation, false},
		{"one counter", 200, `{"status":"completed","usage":{"input_tokens":5}}`, reservation, false},
		{"negative usage", 200, `{"status":"completed","usage":{"input_tokens":-5,"output_tokens":3}}`, reservation, false},
		{"absurd usage", 200, `{"status":"completed","usage":{"input_tokens":5,"output_tokens":99999999}}`, reservation, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, b, usage := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			_, err := c.Run(t.Context(), b, Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50})
			if err == nil || errors.Is(err, ErrBadKey) != tc.badKey {
				t.Fatal(err)
			}
			if u := usageToday(t, usage); u.Reserved != 0 || u.Cost != tc.cost {
				t.Fatalf("%+v, want cost %d", u, tc.cost)
			}
		})
	}
}

// A key an admin replaced during the call isn't the one OpenAI refused.
func TestARefusedOldKeyIsNotTheNewOnes(t *testing.T) {
	keys := &swapKey{key: testKey}
	c, b, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		keys.set("sk-proj-NEW_KEY_abcdefghijklmnop")
		w.WriteHeader(401)
	})
	c.Keys = keys
	if _, err := c.Run(t.Context(), b, Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50}); !errors.Is(err, ErrKeyReplaced) || errors.Is(err, ErrBadKey) {
		t.Fatal(err)
	}
}

// Admit runs before each attempt: a pause set by another scraper during the
// wait before the retry stops it.
func TestAdmitStopsTheRetry(t *testing.T) {
	attempts := 0
	c, b, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(500)
	})
	paused := errors.New("paused")
	calls := 0
	admit := func(context.Context) error {
		if calls++; calls > 1 {
			return paused
		}
		return nil
	}
	if _, err := c.Run(t.Context(), b, Request{Body: map[string]any{}, Model: "m", MaxOutputTokens: 100, InputTokens: 50, Admit: admit}); !errors.Is(err, paused) || attempts != 1 {
		t.Fatal(err, attempts)
	}
}

type swapKey struct {
	mu  sync.Mutex
	key string
}

func (k *swapKey) set(key string) { k.mu.Lock(); k.key = key; k.mu.Unlock() }
func (k *swapKey) AIKey(context.Context) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.key, nil
}
