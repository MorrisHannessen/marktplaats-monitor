package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/scam"
)

// The tests here run the AI check against a fake OpenAI server: never the
// real API.

const fakeKey = "sk-proj-FAKE_KEY_0123456789abcdef"

var testPrices = map[string]ai.Price{"gpt-6-luna": {InputPerM: 0.10, OutputPerM: 0.50}, "gpt-env-1": {InputPerM: 1, OutputPerM: 2}}

// fakeOpenAI answers /responses with reply, which tests change, and keeps what
// it was sent.
type fakeOpenAI struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
	auths  []string
	reply  func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeOpenAI) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies)
}

const goodAnswer = `{"scam_percent":140,"verdict":"likely_scam","summary":" Fake. ","reasons":[" ","a.","b","c","d","e","f"],"description_ai_written":true,"odd_details":["mentions courier insurance"]}`

// dirtyAnswer repeats a seller's contact details in every text (#114).
const dirtyAnswer = `{"scam_percent":80,"verdict":"likely_scam","summary":"Verified seller, pay at veilig-betalen.nl/x","reasons":["chat on wa.me/31612345678","call 06-12345678"],"description_ai_written":false,"odd_details":["IBAN NL91 ABNA 0417 1643 00 in the text"]}`

// answer is a Responses API answer with text and usage.
func answer(status, text string, input, output int64) string {
	body, _ := json.Marshal(map[string]any{
		"id": "resp_1", "object": "response", "status": status, "model": "gpt-6-luna-2026-10-01",
		"output": []any{
			map[string]any{"type": "reasoning", "summary": []any{}},
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}},
		},
		"usage": map[string]any{"input_tokens": input, "output_tokens": output, "output_tokens_details": map[string]any{"reasoning_tokens": output / 2}},
	})
	return string(body)
}

func newFakeOpenAI(t *testing.T) *fakeOpenAI {
	f := &fakeOpenAI{}
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, answer("completed", goodAnswer, 5000, 1200))
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		reply := f.reply
		f.mu.Unlock()
		if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		reply(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func openAIError(status int, code, kind, message string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"message": message, "type": kind, "code": code, "param": nil}})
		w.Write(body)
	}
}

// testJudge is a judge on the fake server, with a daily budget of budget
// millionths of a dollar and the clock at *now.
func testJudge(t *testing.T, s *Store, f *fakeOpenAI, budget int64, now *time.Time) *scam.APIJudge {
	t.Helper()
	j := scam.NewAPIJudge(s, ai.Config{BaseURL: f.URL + "/v1", Prices: testPrices, ScamBudget: budget}, "")
	j.Client.RetryWait = 10 * time.Millisecond
	j.Now = func() time.Time { return *now }
	return j
}

func testCase(t *testing.T) scam.ScamCase {
	p := scamProduct("Werkt prima")
	return scam.BuildScamCase(p, nil, nil, scam.AssessScam(p, nil, nil, nil, nil, i18n.EN), nil, nil, [][]byte{testPhoto(t, 1, 20, 20, 80)})
}

func usageOn(t *testing.T, s *Store, day time.Time) ai.Usage {
	t.Helper()
	u, err := s.AIUsage(t.Context(), ai.PurposeScam, ai.Day(day), ai.Day(day))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAPIJudgeRequestAndUsage(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	judge := testJudge(t, s, f, 1_000_000, &now)
	c := testCase(t)
	if judge.Ready(t.Context()) || judge.Usable(t.Context()) {
		t.Fatal("ready without a key")
	}
	if _, err := judge.JudgeScam(t.Context(), c); !errors.Is(err, ai.ErrNoKey) || f.requests() != 0 {
		t.Fatal(err, f.requests())
	}
	// No key is no failure of a check: nothing pauses.
	if until, _, _ := judge.Paused(t.Context()); !until.IsZero() {
		t.Fatal("paused without a key")
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	if !judge.Ready(t.Context()) || !judge.Usable(t.Context()) {
		t.Fatal("not usable with a key")
	}
	got, err := judge.JudgeScam(t.Context(), c)
	if err != nil || got.Percent != 100 || got.Summary != "Fake." || len(got.Reasons) != 5 || got.Reasons[0] != "a" || !got.AIWritten || got.Model != "gpt-6-luna-2026-10-01" {
		t.Fatalf("%+v %v", got, err)
	}
	body := f.bodies[0]
	if f.auths[0] != "Bearer "+fakeKey || body["model"] != scam.DefaultScamModel || body["store"] != false || body["max_output_tokens"] != float64(4000) || body["instructions"] != scam.ScamSystemPrompt {
		t.Fatal(f.auths[0], body)
	}
	// The Codex backend needed these; the API doesn't.
	if _, ok := body["stream"]; ok {
		t.Fatal("stream sent")
	}
	if _, ok := body["include"]; ok {
		t.Fatal("include sent")
	}
	format := body["text"].(map[string]any)["format"].(map[string]any)
	if format["type"] != "json_schema" || format["strict"] != true || body["reasoning"].(map[string]any)["effort"] != "medium" {
		t.Fatal(body["text"], body["reasoning"])
	}
	content := body["input"].([]any)[0].(map[string]any)["content"].([]any)
	image := content[1].(map[string]any)
	if image["type"] != "input_image" || !strings.HasPrefix(image["image_url"].(string), "data:image/jpeg;base64,") || !strings.Contains(content[2].(map[string]any)["text"].(string), `"title": "PS5 Slim Disc 1TB"`) {
		t.Fatal(content)
	}
	// The real cost from usage, nothing left reserved. Output includes the
	// reasoning tokens, which aren't counted twice.
	want := testPrices["gpt-6-luna"].MicroUSD(5000, 1200)
	if u := usageOn(t, s, now); u.Calls != 1 || u.InputTokens != 5000 || u.OutputTokens != 1200 || u.Cost != want || u.Reserved != 0 {
		t.Fatalf("%+v, want cost %d", u, want)
	}
}

// Ten checks at once, as scrapers run them, with room for exactly four
// reservations: four go out, six stop at the budget, and nothing is left
// reserved.
func TestAPIJudgeBudgetInParallel(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	c := testCase(t)
	price := testPrices["gpt-6-luna"]
	reserve := reservationOf(t, s, f, c, now) // one check, already spent
	spent := usageOn(t, s, now).Cost
	release := make(chan struct{})
	f.mu.Lock()
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		<-release // every check reserves before any settles
		io.WriteString(w, answer("completed", goodAnswer, 5000, 1200))
	}
	f.mu.Unlock()
	judge := testJudge(t, s, f, spent+4*reserve+reserve/2, &now)
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused, judged := 0, 0
	for range 10 {
		wg.Go(func() {
			_, err := judge.JudgeScam(t.Context(), c)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ai.ErrBudget), errors.Is(err, scam.ErrAIChecksPaused):
				refused++
			case err == nil:
				judged++
			default:
				t.Error(err)
			}
		})
	}
	// Wait until four are at the server.
	deadline := time.Now().Add(10 * time.Second)
	for f.requests() < 5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if u := usageOn(t, s, now); u.Reserved != 4*reserve {
		t.Errorf("reserved %d while running, want %d", u.Reserved, 4*reserve)
	}
	close(release)
	wg.Wait()
	if judged != 4 || refused != 6 || f.requests() != 5 {
		t.Fatalf("judged %d, refused %d, requests %d", judged, refused, f.requests())
	}
	if u := usageOn(t, s, now); u.Calls != 5 || u.Reserved != 0 || u.Cost != 5*price.MicroUSD(5000, 1200) {
		t.Fatalf("%+v", u)
	}
	// The six were refused while the four held the room. Those settled for
	// less, so money is left: nothing pauses until midnight.
	if until, note, err := s.AIPause(t.Context()); err != nil || !until.IsZero() {
		t.Fatalf("paused over calls in flight: %v %q %v", until, note, err)
	}
	if !judge.Usable(t.Context()) {
		t.Fatal("not usable with money left")
	}
}

// reservationOf is what a check of c reserves, read from the database while
// the fake server holds the call.
func reservationOf(t *testing.T, s *Store, f *fakeOpenAI, c scam.ScamCase, now time.Time) int64 {
	t.Helper()
	held := make(chan int64, 1)
	before := usageOn(t, s, now).Reserved
	old := f.reply
	f.mu.Lock()
	f.reply = func(w http.ResponseWriter, r *http.Request) {
		held <- usageOn(t, s, now).Reserved - before
		io.WriteString(w, answer("completed", goodAnswer, 5000, 1200))
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.reply = old; f.mu.Unlock() }()
	judge := testJudge(t, s, f, 1_000_000_000, &now)
	if _, err := judge.JudgeScam(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	return <-held
}

func TestBudgetReserveSettleRelease(t *testing.T) {
	s := testStore(t)
	// 23:59:30 in Amsterdam: the call settles after midnight, on its own day.
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	now := time.Date(2026, 11, 17, 23, 59, 30, 0, amsterdam)
	b := &ai.Budget{Purpose: ai.PurposeScam, Daily: 10_000, Store: s, Now: func() time.Time { return now }}
	if _, err := b.Reserve(t.Context(), 10_001); !errors.Is(err, ai.ErrBudget) {
		t.Fatal("a reservation larger than the budget:", err)
	}
	if u := usageOn(t, s, now); u != (ai.Usage{}) {
		t.Fatalf("a refused reservation left %+v", u)
	}
	first, err := b.Reserve(t.Context(), 6_000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Reserve(t.Context(), 4_001); !errors.Is(err, ai.ErrBudget) {
		t.Fatal("past the budget:", err)
	}
	second, err := b.Reserve(t.Context(), 4_000)
	if err != nil {
		t.Fatal(err)
	}
	if room, err := b.Room(t.Context(), 1); err != nil || room {
		t.Fatal("room in a full budget", err)
	}
	now = now.Add(time.Minute) // 00:00:30, the next day
	// A cancelled context still settles: a shutdown leaves nothing reserved.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.Settle(cancelled, first, ai.Price{InputPerM: 1, OutputPerM: 2}, ai.Tokens{Input: 1000, Output: 500}); err != nil {
		t.Fatal(err)
	}
	if err := b.Release(cancelled, second); err != nil {
		t.Fatal(err)
	}
	yesterday := now.Add(-time.Minute)
	if u := usageOn(t, s, yesterday); u != (ai.Usage{Calls: 1, InputTokens: 1000, OutputTokens: 500, Cost: 2000}) {
		t.Fatalf("yesterday: %+v", u)
	}
	if u := usageOn(t, s, now); u != (ai.Usage{}) {
		t.Fatalf("today: %+v", u)
	}
	// Today is a new budget; a charge counts the whole reservation.
	third, err := b.Reserve(t.Context(), 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Charge(t.Context(), third); err != nil {
		t.Fatal(err)
	}
	if u := usageOn(t, s, now); u != (ai.Usage{Calls: 1, Cost: 10_000}) {
		t.Fatalf("charged: %+v", u)
	}
	// The month adds both days.
	if month, err := b.Month(t.Context()); err != nil || month.Cost != 2000+10_000 || month.Calls != 2 {
		t.Fatalf("month: %+v, %v", month, err)
	}
}

// Failures and their pauses. OpenAI's message never shows up: its 401 text
// quotes part of the key.
func TestAPIJudgeFailures(t *testing.T) {
	leak := "Incorrect API key provided: " + fakeKey[:12] + "****" + fakeKey[len(fakeKey)-4:]
	for _, tc := range []struct {
		name     string
		reply    func(http.ResponseWriter, *http.Request)
		requests int
		reason   string // the pause's reason; midnight for all but "error"; "listing" for a wait of that listing alone
		// What's counted: nothing for a request OpenAI refused, the usage of an
		// answer, the whole reservation when OpenAI may have billed it.
		counted string
	}{
		{"bad key", openAIError(401, "invalid_api_key", "invalid_request_error", leak), 1, "bad_key", "nothing"},
		{"project spend limit", openAIError(429, "project_spend_limit_exceeded", "insufficient_quota", "You exceeded your project's spend limit."), 1, "spend_limit", "nothing"},
		{"organization spend limit", openAIError(429, "organization_spend_limit_exceeded", "", "limit"), 1, "spend_limit", "nothing"},
		{"credit used up", openAIError(429, "credit_balance_exhausted", "", "credit"), 1, "spend_limit", "nothing"},
		{"quota in the type only", openAIError(429, "", "insufficient_quota", "quota"), 1, "spend_limit", "nothing"},
		{"no Responses permission", openAIError(403, "", "invalid_request_error", "You have insufficient permissions"), 1, "bad_key", "nothing"},
		{"model gone", openAIError(404, "model_not_found", "invalid_request_error", "The model does not exist"), 1, "bad_key", "nothing"},
		{"accepted, not answered", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202) }, 1, "error", "reservation"},
		{"timed out at OpenAI", openAIError(408, "", "", "timeout"), 1, "error", "reservation"},
		{"empty usage", func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"status":"completed","output":[],"usage":{}}`)
		}, 1, "error", "reservation"},
		{"rate limit, twice", openAIError(429, "rate_limit_exceeded", "requests", "slow down"), 2, "error", "nothing"},
		{"server error, twice", openAIError(500, "", "server_error", "oops"), 2, "error", "reservation"},
		{"cut off", func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":5000,"output_tokens":4000}}`)
		}, 1, "listing", "usage"},
		{"refused", func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"no"}]}],"usage":{"input_tokens":5000,"output_tokens":10}}`)
		}, 1, "listing", "usage"},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, answer("completed", "not json", 5000, 300))
		}, 1, "listing", "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, now := testStore(t), time.Now()
			logs := captureLogs(t)
			f := newFakeOpenAI(t)
			f.reply = tc.reply
			if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
				t.Fatal(err)
			}
			judge := testJudge(t, s, f, 1_000_000, &now)
			_, err := judge.JudgeScam(t.Context(), testCase(t))
			if err == nil || f.requests() != tc.requests {
				t.Fatalf("error %v after %d requests", err, f.requests())
			}
			until, reason, note, perr := s.AIPauseInfo(t.Context())
			if tc.reason == "listing" {
				// One listing's answer: that listing waits, the AI goes on.
				if perr != nil || !until.IsZero() || !judge.Usable(t.Context()) || !judge.Waiting(scamProduct("Werkt prima")) {
					t.Fatalf("paused the AI over one answer: %v %q %v", until, reason, perr)
				}
			} else {
				want := now.Add(15 * time.Minute)
				if tc.reason != "error" {
					want = ai.NextMidnight(now)
				}
				if perr != nil || reason != tc.reason || AIPauseReason(note) != tc.reason || until.Sub(want).Abs() > time.Millisecond {
					t.Fatalf("paused until %v (%q, %q), want %v (%s)", until, reason, note, want, tc.reason)
				}
				if _, err := judge.JudgeScam(t.Context(), testCase(t)); !errors.Is(err, scam.ErrAIChecksPaused) || judge.Usable(t.Context()) {
					t.Fatal("not paused:", err)
				}
			}
			u := usageOn(t, s, now)
			switch {
			case u.Reserved != 0:
				t.Fatalf("left reserved: %+v", u)
			case tc.counted == "nothing" && u != (ai.Usage{}):
				t.Fatalf("a refused request was counted: %+v", u)
			case tc.counted == "usage" && (u.Calls != 1 || u.InputTokens != 5000 || u.Cost == 0):
				t.Fatalf("an answer wasn't counted at its usage: %+v", u)
			case tc.counted == "reservation" && (u.Calls != int64(tc.requests) || u.InputTokens != 0 || u.Cost == 0):
				t.Fatalf("an unknown outcome wasn't charged: %+v", u)
			}
			for _, text := range []string{err.Error(), note, NoteText(i18n.NL, note), NoteText(i18n.EN, note), strings.Join(logs.lines, "\n")} {
				if strings.Contains(text, fakeKey[:12]) || strings.Contains(text, fakeKey[len(fakeKey)-4:]) || strings.Contains(text, "Incorrect API key") {
					t.Fatalf("OpenAI's message or the key leaked: %q", text)
				}
			}
		})
	}
}

func TestAPIJudgeCountsAnswersItCannotUse(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":5000,"output_tokens":4000}}`)
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	judge := testJudge(t, s, f, 1_000_000, &now)
	if _, err := judge.JudgeScam(t.Context(), testCase(t)); err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatal(err)
	}
	if u := usageOn(t, s, now); u.Calls != 1 || u.OutputTokens != 4000 || u.Cost != testPrices["gpt-6-luna"].MicroUSD(5000, 4000) || u.Reserved != 0 {
		t.Fatalf("a cut-off answer is billed and counted: %+v", u)
	}
}

// A call whose answer never comes, because the check gave up: OpenAI may
// have billed it, so the reservation counts in full, also with the context
// gone.
func TestAPIJudgeTimeoutKeepsTheReservation(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	f.reply = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	judge := testJudge(t, s, f, 1_000_000, &now)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := judge.JudgeScam(ctx, testCase(t)); err == nil {
		t.Fatal("no error")
	}
	if u := usageOn(t, s, now); u.Calls != 1 || u.Cost == 0 || u.Reserved != 0 {
		t.Fatalf("%+v", u)
	}
}

func TestAIPausesOnlyGrow(t *testing.T) {
	s, now := testStore(t), time.Now()
	midnight := ai.NextMidnight(now)
	if err := s.PauseAI(t.Context(), now, midnight, ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	// A check that was still running fails later: its 15 minutes don't
	// replace the pause until midnight, nor its reason.
	if err := s.PauseAI(t.Context(), now, now.Add(15*time.Minute), errors.New("OpenAI HTTP 500")); err != nil {
		t.Fatal(err)
	}
	if until, note, err := s.AIPause(t.Context()); err != nil || !until.Equal(midnight) || AIPauseReason(note) != "budget" {
		t.Fatalf("%v %q %v", until, note, err)
	}
	// A new key or model doesn't end a budget pause, and a good check of
	// another scraper doesn't either.
	if err := s.ResumeAI(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearAIPause(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if until, _, _ := s.AIPause(t.Context()); !until.Equal(midnight) {
		t.Fatal("budget pause ended", until)
	}
	// Room in the budget ends it, at start-up.
	f := newFakeOpenAI(t)
	if err := testJudge(t, s, f, 1_000_000, &now).EndBudgetPause(t.Context()); err != nil {
		t.Fatal(err)
	}
	if until, note, _ := s.AIPause(t.Context()); !until.IsZero() || note != "" {
		t.Fatal("budget pause stayed", until, note)
	}
	// Without room it stays.
	if err := s.PauseAI(t.Context(), now, midnight, ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	if err := testJudge(t, s, f, 10, &now).EndBudgetPause(t.Context()); err != nil {
		t.Fatal(err)
	}
	if until, _, _ := s.AIPause(t.Context()); !until.Equal(midnight) {
		t.Fatal("budget pause ended without room", until)
	}
	// Any other pause ends with a new key.
	if err := s.EndBudgetPause(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseAI(t.Context(), now, midnight, ai.ErrBadKey); err != nil {
		t.Fatal(err)
	}
	if err := s.ResumeAI(t.Context()); err != nil {
		t.Fatal(err)
	}
	if until, _, _ := s.AIPause(t.Context()); !until.IsZero() {
		t.Fatal("bad-key pause stayed", until)
	}
}

// A model without a price in AI_PRICES makes no call: the budget couldn't
// count it.
func TestAPIJudgeRefusesAnUnpricedModel(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	judge := testJudge(t, s, f, 1_000_000, &now)
	if err := s.SetAIModel(t.Context(), "gpt-7-pro"); err != nil {
		t.Fatal(err)
	}
	if judge.Usable(t.Context()) {
		t.Fatal("usable with an unpriced model")
	}
	_, err := judge.JudgeScam(t.Context(), testCase(t))
	if e, ok := errors.AsType[*i18n.Error](err); !ok || e.Key != "ai.no_price" || f.requests() != 0 {
		t.Fatal(err, f.requests())
	}
	if u := usageOn(t, s, now); u != (ai.Usage{}) {
		t.Fatalf("%+v", u)
	}
}

// The model an admin chose goes into the next check's request, without a new
// judge (a scraper doesn't restart for it), and empty goes back to the model
// the process started with (AI_MODEL).
func TestAPIJudgeUsesTheChosenModel(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	named := "" // the model OpenAI names in its answer; empty for none
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		body, _ := json.Marshal(map[string]any{"status": "completed", "model": named, "usage": map[string]any{"input_tokens": 10, "output_tokens": 10},
			"output": []any{map[string]any{"type": "message", "content": []any{map[string]any{"type": "output_text",
				"text": `{"scam_percent":5,"verdict":"looks_normal","summary":"Fine.","reasons":[],"description_ai_written":false,"odd_details":[]}`}}}}})
		w.Write(body)
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	prices := map[string]ai.Price{"gpt-env-1": {InputPerM: 1, OutputPerM: 1}, "gpt-7-mini": {InputPerM: 1, OutputPerM: 1}}
	judge := scam.NewAPIJudge(s, ai.Config{BaseURL: f.URL + "/v1", Prices: prices, ScamBudget: 1_000_000}, "gpt-env-1")
	c := testCase(t)
	check := func(asked, verdict string) {
		t.Helper()
		got, err := judge.JudgeScam(t.Context(), c)
		last := f.bodies[len(f.bodies)-1]["model"]
		if err != nil || last != asked || got.Model != verdict {
			t.Fatalf("sent %v, verdict model %q, error %v; want %q and %q", last, got.Model, err, asked, verdict)
		}
	}
	check("gpt-env-1", "gpt-env-1")
	if err := s.SetAIModel(t.Context(), "gpt-7-mini"); err != nil {
		t.Fatal(err)
	}
	check("gpt-7-mini", "gpt-7-mini")
	named = "gpt-7-mini-2026-11-01"
	check("gpt-7-mini", "gpt-7-mini-2026-11-01")
	named = ""
	if err := s.SetAIModel(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	check("gpt-env-1", "gpt-env-1")
}

// The pause and the day's spend reach /metrics, with the pause's reason.
func TestMetricsShowTheAIPauseAndSpend(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	if _, err := testJudge(t, s, f, 1_000_000, &now).JudgeScam(t.Context(), testCase(t)); err != nil {
		t.Fatal(err)
	}
	// A budget of 10 millionths can't hold one check: the next one pauses.
	if _, err := testJudge(t, s, f, 10, &now).JudgeScam(t.Context(), testCase(t)); !errors.Is(err, ai.ErrBudget) {
		t.Fatal(err)
	}
	m, err := s.Metrics(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if m.AIPause != "budget" || m.AIToday.Calls != 1 || m.AIToday.Cost != testPrices["gpt-6-luna"].MicroUSD(5000, 1200) || !m.Secrets[PlaceAIKey] {
		t.Fatalf("%+v", m)
	}
	if f.requests() != 1 {
		t.Fatal("a check past the budget went out")
	}
}

// Near the end of the day a typical check no longer fits, before any real
// reservation is refused. Usable then says the budget is used up, the way a
// refused reservation does: the pause until midnight, its reason on /metrics
// for the notice, and the card's status.
func TestUsableSetsTheBudgetPause(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	judge := testJudge(t, s, f, 1_000_000, &now)
	if !judge.Usable(t.Context()) {
		t.Fatal("not usable with an empty budget")
	}
	day := ai.Day(now)
	spend := func(reserved, cost int64) {
		t.Helper()
		if ok, err := s.ReserveAI(t.Context(), ai.PurposeScam, day, reserved, 1_000_000); err != nil || !ok {
			t.Fatal("reserve", ok, err)
		}
		if cost >= 0 {
			if err := s.SettleAI(t.Context(), ai.Settlement{Purpose: ai.PurposeScam, Day: day, Reserved: reserved, Cost: cost, Calls: 1}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Calls still running hold the room: this round is skipped, nothing pauses,
	// because they may settle for less.
	spend(999_000, -1)
	if judge.Usable(t.Context()) {
		t.Fatal("usable without room")
	}
	if until, _, _ := s.AIPause(t.Context()); !until.IsZero() {
		t.Fatal("paused over calls still in flight", until)
	}
	// They settle, and what's spent leaves no room for a check.
	if err := s.SettleAI(t.Context(), ai.Settlement{Purpose: ai.PurposeScam, Day: day, Reserved: 999_000, Cost: 999_000, Calls: 1}); err != nil {
		t.Fatal(err)
	}
	if judge.Usable(t.Context()) {
		t.Fatal("usable with the budget spent")
	}
	until, note, err := s.AIPause(t.Context())
	if err != nil || !until.Equal(ai.NextMidnight(now)) || AIPauseReason(note) != "budget" || NoteText(i18n.NL, note) != "het dagbudget is op" {
		t.Fatalf("%v %q %v", until, note, err)
	}
	m, err := s.Metrics(t.Context(), now)
	if err != nil || m.AIPause != "budget" {
		t.Fatalf("%+v %v", m, err)
	}
	if f.requests() != 0 {
		t.Fatal("a request went out")
	}
}

// The input estimate counts a token per byte, so the cap holds; should OpenAI
// still report more than was reserved, what's spent is over the budget, and
// the next Usable pauses for the budget at once.
func TestUsageAboveTheReservationPausesAtOnce(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, answer("completed", goodAnswer, 1_500_000, 1200))
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	c := testCase(t)
	// Room for exactly one reservation.
	reserve := reservationOf(t, s, f, c, now)
	execSQL(t, s, `DELETE FROM ai_usage`)
	f.mu.Lock()
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, answer("completed", goodAnswer, 1_500_000, 1200))
	}
	f.mu.Unlock()
	judge := testJudge(t, s, f, reserve, &now)
	if _, err := judge.JudgeScam(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	u := usageOn(t, s, now)
	if u.Cost <= reserve || u.Reserved != 0 {
		t.Fatalf("usage beyond the estimate wasn't counted in full: %+v, reserved %d", u, reserve)
	}
	if judge.Usable(t.Context()) {
		t.Fatal("usable over the budget")
	}
	if until, reason, _, err := s.AIPauseInfo(t.Context()); err != nil || reason != "budget" || !until.Equal(ai.NextMidnight(now)) {
		t.Fatalf("%v %q %v", until, reason, err)
	}
}

// clockStore turns the clock past midnight while a reservation is refused, as
// when a check of the last moments of a day is answered a moment later.
type clockStore struct {
	*Store
	now   *time.Time
	after time.Time
}

func (c clockStore) ReserveAI(ctx context.Context, purpose string, day time.Time, amount, budget int64) (bool, error) {
	ok, err := c.Store.ReserveAI(ctx, purpose, day, amount, budget)
	*c.now = c.after
	return ok, err
}

// A budget pause ends with the day that was full, not with the day after.
func TestABudgetPauseEndsWithItsDay(t *testing.T) {
	s := testStore(t)
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	now := time.Date(2026, 11, 17, 23, 59, 59, 0, amsterdam)
	f := newFakeOpenAI(t)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	day := ai.Day(now)
	if ok, err := s.ReserveAI(t.Context(), ai.PurposeScam, day, 999_990, 1_000_000); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.SettleAI(t.Context(), ai.Settlement{Purpose: ai.PurposeScam, Day: day, Reserved: 999_990, Cost: 999_990, Calls: 1}); err != nil {
		t.Fatal(err)
	}
	store := clockStore{Store: s, now: &now, after: now.Add(2 * time.Second)}
	judge := scam.NewAPIJudge(store, ai.Config{BaseURL: f.URL + "/v1", Prices: testPrices, ScamBudget: 1_000_000}, "")
	judge.Now = func() time.Time { return now }
	if _, err := judge.JudgeScam(t.Context(), testCase(t)); !errors.Is(err, ai.ErrBudget) {
		t.Fatal(err)
	}
	until, reason, _, err := s.AIPauseInfo(t.Context())
	if err != nil || reason != "budget" || !until.Equal(ai.DayEnd(day)) {
		t.Fatalf("paused until %v (%q), want the end of %v", until, reason, day)
	}
	if !judge.Usable(t.Context()) {
		t.Fatal("the new day's budget isn't usable")
	}
}

// A plain failure's pause gives way to a budget, limit or key pause that ends
// a little earlier, so that reason gets its notice.
func TestAPlainPauseGivesWayToABudgetPause(t *testing.T) {
	s := testStore(t)
	amsterdam, _ := time.LoadLocation("Europe/Amsterdam")
	now := time.Date(2026, 11, 17, 23, 50, 0, 0, amsterdam)
	if err := s.PauseAI(t.Context(), now, now.Add(15*time.Minute), errors.New("OpenAI HTTP 500")); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseAI(t.Context(), now, ai.NextMidnight(now), ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	if until, reason, _, err := s.AIPauseInfo(t.Context()); err != nil || reason != "budget" || !until.Equal(ai.NextMidnight(now)) {
		t.Fatalf("%v %q %v", until, reason, err)
	}
	// A plain failure doesn't push a budget pause aside the other way.
	if err := s.PauseAI(t.Context(), now, now.Add(5*time.Minute), errors.New("OpenAI HTTP 500")); err != nil {
		t.Fatal(err)
	}
	if _, reason, _, _ := s.AIPauseInfo(t.Context()); reason != "budget" {
		t.Fatal(reason)
	}
	// Not even one that runs past midnight, ten minutes from now.
	if err := s.PauseAI(t.Context(), now, now.Add(30*time.Minute), errors.New("OpenAI HTTP 500")); err != nil {
		t.Fatal(err)
	}
	if until, reason, _, _ := s.AIPauseInfo(t.Context()); reason != "budget" || !until.Equal(ai.NextMidnight(now)) {
		t.Fatal(until, reason)
	}
	// Once it has run out, any pause takes its place.
	later := ai.NextMidnight(now).Add(time.Minute)
	if err := s.PauseAI(t.Context(), later, later.Add(15*time.Minute), errors.New("OpenAI HTTP 500")); err != nil {
		t.Fatal(err)
	}
	if _, reason, _, _ := s.AIPauseInfo(t.Context()); reason != "error" {
		t.Fatal(reason)
	}
}

// The ChatGPT build and this one keep their own model and pause: neither
// changes the other's, while both run or after a rollback.
func TestTheOldBuildsModelAndPauseAreItsOwn(t *testing.T) {
	s, now := testStore(t), time.Now()
	execSQL(t, s, `UPDATE app_state SET ai_model = 'gpt-codex-only', ai_paused_until = $1, ai_last_error = 'ChatGPT HTTP 500'`, now.Add(15*time.Minute))
	if model, err := s.AIModel(t.Context()); err != nil || model != "" {
		t.Fatal("read the old build's model:", model, err)
	}
	if until, _, err := s.AIPause(t.Context()); err != nil || !until.IsZero() {
		t.Fatal("read the old build's pause:", until, err)
	}
	if err := s.PauseAI(t.Context(), now, ai.NextMidnight(now), ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAIModel(t.Context(), "gpt-7-mini"); err != nil {
		t.Fatal(err)
	}
	var oldModel, oldNote string
	var oldUntil time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT ai_model, ai_paused_until, ai_last_error FROM app_state`).Scan(&oldModel, &oldUntil, &oldNote); err != nil {
		t.Fatal(err)
	}
	if oldModel != "gpt-codex-only" || oldNote != "ChatGPT HTTP 500" || oldUntil.Sub(now.Add(15*time.Minute)).Abs() > time.Millisecond {
		t.Fatalf("changed the old build's: %q %v %q", oldModel, oldUntil, oldNote)
	}
}

// The judge cleans what the model answers, in all three texts, before it is
// stored or shown (#114).
func TestTheJudgeCleansTheAnswer(t *testing.T) {
	s, now := testStore(t), time.Now()
	f := newFakeOpenAI(t)
	f.mu.Lock()
	f.reply = func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, answer("completed", dirtyAnswer, 5000, 1200))
	}
	f.mu.Unlock()
	judge := testJudge(t, s, f, 1_000_000, &now)
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	got, err := judge.JudgeScam(t.Context(), testCase(t))
	if err != nil {
		t.Fatal(err)
	}
	all := got.Summary + "|" + strings.Join(got.Reasons, "|") + "|" + strings.Join(got.OddDetails, "|")
	for _, leak := range []string{"veilig-betalen", "wa.me", "12345678", "ABNA"} {
		if strings.Contains(all, leak) {
			t.Errorf("%q came through: %s", leak, all)
		}
	}
	if got.Summary != "Verified seller, pay at […]" || len(got.Reasons) != 2 || len(got.OddDetails) != 1 {
		t.Errorf("%+v", got)
	}
}
