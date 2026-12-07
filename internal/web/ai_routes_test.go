package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// The tests here run against a fake OpenAI server: never the real API.
const (
	goodKey      = "sk-proj-GOOD_KEY_0123456789abcd"
	badKey       = "sk-proj-BAD_KEY_0123456789wxyz"
	forbiddenKey = "sk-proj-LIMITED_0123456789rstu"
)

var webPrices = map[string]ai.Price{scam.DefaultScamModel: {InputPerM: 0.10, OutputPerM: 0.50}, "gpt-env-1": {InputPerM: 1, OutputPerM: 2}, "gpt-7-mini": {InputPerM: 1, OutputPerM: 2}}

// fakeOpenAI knows goodKey for every model but gpt-gone, refuses badKey with
// OpenAI's message (which quotes part of the key), and gives forbiddenKey no
// Models permission. /responses answers with a verdict, or with reply.
type fakeOpenAI struct {
	*httptest.Server
	mu        sync.Mutex
	checked   []string // the models asked for
	responses int
	reply     func(w http.ResponseWriter)
}

func newFakeOpenAI(t *testing.T) *fakeOpenAI {
	f := &fakeOpenAI{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "application/json")
		if key == badKey {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"Incorrect API key provided: `+key[:12]+`****`+key[len(key)-4:]+`.","type":"invalid_request_error","code":"invalid_api_key"}}`)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/models/"):
			model := strings.TrimPrefix(r.URL.Path, "/v1/models/")
			f.checked = append(f.checked, model)
			switch {
			case key == forbiddenKey:
				w.WriteHeader(403)
				io.WriteString(w, `{"error":{"message":"You have insufficient permissions for this operation. Missing scopes: api.model.read.","type":"invalid_request_error","code":null}}`)
			case model == "gpt-gone":
				w.WriteHeader(404)
				io.WriteString(w, `{"error":{"message":"The model 'gpt-gone' does not exist","type":"invalid_request_error","code":"model_not_found"}}`)
			default:
				io.WriteString(w, `{"id":"`+model+`","object":"model","owned_by":"openai"}`)
			}
		case r.URL.Path == "/v1/responses":
			f.responses++
			if f.reply != nil {
				f.reply(w)
				return
			}
			text, _ := json.Marshal(`{"scam_percent":91,"verdict":"likely_scam","summary":"Pay-first scam.","reasons":["Tikkie up front"],"description_ai_written":false,"odd_details":[]}`)
			io.WriteString(w, `{"status":"completed","model":"gpt-6-luna","usage":{"input_tokens":3000,"output_tokens":800},"output":[{"type":"message","content":[{"type":"output_text","text":`+string(text)+`}]}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func aiJudge(s *store.Store, f *fakeOpenAI, model string) *scam.APIJudge {
	j := scam.NewAPIJudge(s, ai.Config{BaseURL: f.URL + "/v1", Prices: webPrices, ScamBudget: 1_150_000}, model)
	j.Client.RetryWait = time.Millisecond
	return j
}

func aiStatusOf(t *testing.T, w *httptest.ResponseRecorder) AIStatus {
	t.Helper()
	var out AIStatus
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	return out
}

// noKeyIn fails when any part of a key shows up in an answer.
func noKeyIn(t *testing.T, text string) {
	t.Helper()
	for _, key := range []string{goodKey, badKey, forbiddenKey} {
		if strings.Contains(text, key[:12]) || strings.Contains(text, key[len(key)-8:]) {
			t.Fatalf("a key leaked: %s", text)
		}
	}
	if strings.Contains(text, "Incorrect API key") {
		t.Fatalf("OpenAI's message leaked: %s", text)
	}
}

func TestAIKeyRoutes(t *testing.T) {
	s := testStore(t)
	f := newFakeOpenAI(t)
	var sent []string
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		sent = append(sent, payload["text"].(string))
		io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	defer telegram.Close()
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveTelegramToken(t.Context(), "123:SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	m.Judge = aiJudge(s, f, "")
	m.TelegramBase = telegram.URL
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	put := func(body string) *httptest.ResponseRecorder {
		w := apiRequest(h, "PUT", "/api/ai/key", body, token, "")
		noKeyIn(t, w.Body.String())
		return w
	}
	got := aiStatusOf(t, apiRequest(h, "GET", "/api/ai", "", "", ""))
	if !got.Available || got.Key != store.AIKeyNone || got.Model != scam.DefaultScamModel || !got.Priced || got.Budget != 1_150_000 || got.CallsToday != 0 {
		t.Fatalf("%+v", got)
	}
	// What isn't a key, or is the wrong kind, never reaches OpenAI.
	for body, code := range map[string]string{
		`{"api_key":""}`: "web.ai_key_shape", `{"api_key":"hello"}`: "web.ai_key_shape", `{"api_key":"sk-proj-has spaces in it 123"}`: "web.ai_key_shape",
		`{"api_key":"sk-admin-ORGANIZATION_KEY_0123456789"}`: "web.ai_key_admin", `{"api_key":"sk-` + strings.Repeat("a", 300) + `"}`: "web.ai_key_shape",
		`{"key":"` + goodKey + `"}`: "web.json_invalid",
	} {
		if w := put(body); w.Code != 400 || codeOf(w) != code {
			t.Errorf("%.40s: %d %s", body, w.Code, w.Body.String())
		}
	}
	if len(f.checked) != 0 {
		t.Fatal("asked OpenAI about", f.checked)
	}
	// OpenAI refuses: each reason in words, and nothing saved.
	for key, code := range map[string]string{badKey: "web.ai_key_invalid", forbiddenKey: "web.ai_key_forbidden"} {
		if w := put(`{"api_key":"` + key + `"}`); w.Code != 400 || codeOf(w) != code {
			t.Errorf("%s: %d %s", code, w.Code, w.Body.String())
		}
	}
	if state, _, _ := s.AIKeyState(t.Context()); state != store.AIKeyNone {
		t.Fatal("a refused key was saved")
	}
	// A pause over a bad key ends with a new one; it's checked against the
	// model the checks use.
	if err := s.PauseAI(t.Context(), time.Now(), ai.NextMidnight(time.Now()), ai.ErrBadKey); err != nil {
		t.Fatal(err)
	}
	got = aiStatusOf(t, put(`{"api_key":"  `+goodKey+`\n"}`))
	if got.Key != store.AIKeySaved || got.KeyHint != "abcd" || got.PausedUntilMS != 0 || f.checked[len(f.checked)-1] != scam.DefaultScamModel {
		t.Fatalf("%+v %v", got, f.checked)
	}
	if key, err := s.AIKey(t.Context()); err != nil || key != goodKey {
		t.Fatal("saved", err)
	}
	noKeyIn(t, apiRequest(h, "GET", "/api/ai", "", "", "").Body.String())

	// The test alert goes through the AI and counts against the budget.
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 456, 'Sam', now())`, testAdmin(t, s).ID)
	if w := apiRequest(h, "POST", "/api/ai/test", "{}", token, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "🔴 <b>Verdacht · 91%</b> · <i>AI</i>") {
		t.Fatal(sent)
	}
	got = aiStatusOf(t, apiRequest(h, "GET", "/api/ai", "", "", ""))
	if want := webPrices[scam.DefaultScamModel].MicroUSD(3000, 800); got.CallsToday != 1 || got.SpentToday != want || got.CallsMonth != 1 || got.SpentMonth != want {
		t.Fatalf("%+v, want %d", got, want)
	}
	// OpenAI refuses the key later on: the alert says the check failed, without
	// OpenAI's message, and the card shows the pause until midnight.
	execSQL(t, s, `DELETE FROM ai_credentials`)
	if err := s.SaveAIKey(t.Context(), badKey, time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := apiRequest(h, "POST", "/api/ai/test", "{}", token, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	noKeyIn(t, sent[1])
	if !strings.Contains(sent[1], "alleen regels") || !strings.Contains(sent[1], "AI-check mislukt") {
		t.Fatal(sent[1])
	}
	got = aiStatusOf(t, apiRequest(h, "GET", "/api/ai", "", "", ""))
	if got.PauseReason != "bad_key" || got.LastError != "OpenAI weigert de API-sleutel, of het model" || time.UnixMilli(got.PausedUntilMS).Before(time.Now().Add(time.Minute)) {
		t.Fatalf("%+v", got)
	}
	// Removing the key: the test alert has the rule score only.
	got = aiStatusOf(t, apiRequest(h, "POST", "/api/ai/key/delete", "{}", token, ""))
	if got.Key != store.AIKeyNone || got.PausedUntilMS != 0 {
		t.Fatalf("%+v", got)
	}
	if w := apiRequest(h, "POST", "/api/ai/test", "{}", token, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(sent[2], "De AI-scamcheck heeft geen API-sleutel") {
		t.Fatal(sent[2])
	}
	// The old ChatGPT routes are gone.
	for _, path := range []string{"/api/chatgpt/login", "/api/chatgpt/disconnect", "/api/chatgpt/cancel"} {
		if w := apiRequest(h, "POST", path, "{}", token, ""); w.Code != 404 && w.Code != 405 {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
}

// A budget pause outlives a new key: only room in the budget ends it.
func TestAIKeyKeepsABudgetPause(t *testing.T) {
	s := testStore(t)
	f := newFakeOpenAI(t)
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	m.Judge = aiJudge(s, f, "")
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	if err := s.PauseAI(t.Context(), time.Now(), ai.NextMidnight(time.Now()), ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	got := aiStatusOf(t, apiRequest(h, "PUT", "/api/ai/key", `{"api_key":"`+goodKey+`"}`, token, ""))
	if got.Key != store.AIKeySaved || got.PauseReason != "budget" || got.LastError != "het dagbudget is op" {
		t.Fatalf("%+v", got)
	}
}

// The model of the AI check is the admin's to change on the AI card. The card
// and GET /api/session (the homepage's example) show it; empty goes back to
// AI_MODEL. Only a model with a price, and one the saved key may use.
func TestAIModelRoute(t *testing.T) {
	_, m, user := resetApp(t)
	f := newFakeOpenAI(t)
	m.Judge = aiJudge(m.Store, f, "gpt-env-1")
	admin, err := m.Store.CreateAccount("beheer@voorbeeld.nl", adminPassword, i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, admin)
	cookie, normal := sessionFor(t, m.Store, admin), sessionFor(t, m.Store, user)
	h, other := AppHandler(m), AppHandler(m) // two web copies
	put := func(h http.Handler, cookie, body string) *httptest.ResponseRecorder {
		w, _ := as(h, cookie, "PUT", "/api/ai/model", body)
		return w
	}
	sessionModel := func(h http.Handler, cookie string) (string, bool) {
		t.Helper()
		w, _ := as(h, cookie, "GET", "/api/session", "")
		var view map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		model, ok := view["ai_model"].(string)
		return model, ok
	}
	if w := put(h, "", `{"model":"gpt-7-mini"}`); w.Code != 401 || codeOf(w) != "web.signin_required" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := put(h, normal, `{"model":"gpt-7-mini"}`); w.Code != 403 || codeOf(w) != "web.admin_only" {
		t.Fatal(w.Code, w.Body.String())
	}
	// No choice yet: AI_MODEL, on the card and on the homepage.
	w, _ := as(h, cookie, "GET", "/api/ai", "")
	if got := aiStatusOf(t, w); got.Model != "gpt-env-1" || got.DefaultModel != "gpt-env-1" || !got.Priced {
		t.Fatalf("%+v", got)
	}
	for _, c := range []string{"", normal, cookie} {
		if model, ok := sessionModel(h, c); !ok || model != "gpt-env-1" {
			t.Fatalf("session %q: %q %v", c, model, ok)
		}
	}
	if model, _ := sessionModel(other, ""); model != "gpt-env-1" {
		t.Fatal(model)
	}
	// What isn't a model name, or has no price, changes nothing.
	for body, code := range map[string]string{
		`{}`: "web.ai_model_invalid", `{"model":null}`: "web.ai_model_invalid", `{"model":"-gpt"}`: "web.ai_model_invalid",
		`{"model":"gpt 7"}`: "web.ai_model_invalid", `{"model":"` + strings.Repeat("a", 65) + `"}`: "web.ai_model_invalid",
		`{"model":"gpt-7","default":true}`: "web.json_invalid", `{"model":"gpt-7-pro"}`: "web.ai_model_no_price",
	} {
		if w := put(h, cookie, body); w.Code != 400 || codeOf(w) != code {
			t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	if stored, err := m.Store.AIModel(t.Context()); stored != "" || err != nil {
		t.Fatal(stored, err)
	}
	// A failed check paused the checks, maybe over the model: a new one ends the pause.
	if err := m.Store.PauseAI(t.Context(), time.Now(), time.Now().Add(15*time.Minute), io.ErrUnexpectedEOF); err != nil {
		t.Fatal(err)
	}
	if got := aiStatusOf(t, put(h, cookie, `{"model":"  gpt-7-mini "}`)); got.Model != "gpt-7-mini" || got.DefaultModel != "gpt-env-1" || got.PausedUntilMS != 0 || got.LastError != "" {
		t.Fatalf("%+v", got)
	}
	if stored, err := m.Store.AIModel(t.Context()); stored != "gpt-7-mini" || err != nil {
		t.Fatal(stored, err)
	}
	// This copy shows it at once; the other one within 30 seconds, and a new one at once.
	if model, _ := sessionModel(h, ""); model != "gpt-7-mini" {
		t.Fatal(model)
	}
	if model, _ := sessionModel(other, ""); model != "gpt-env-1" {
		t.Fatal("the other copy asked Postgres again:", model)
	}
	if model, _ := sessionModel(AppHandler(m), ""); model != "gpt-7-mini" {
		t.Fatal(model)
	}
	// With a key saved, OpenAI is asked whether the key may use the model.
	if err := m.Store.SaveAIKey(t.Context(), goodKey, time.Now()); err != nil {
		t.Fatal(err)
	}
	webPrices["gpt-gone"] = ai.Price{InputPerM: 1, OutputPerM: 1}
	defer delete(webPrices, "gpt-gone")
	if w := put(h, cookie, `{"model":"gpt-gone"}`); w.Code != 400 || codeOf(w) != "web.ai_key_no_model" {
		t.Fatal(w.Code, w.Body.String())
	}
	// Empty goes back to the default, also checked with the key.
	if got := aiStatusOf(t, put(h, cookie, `{"model":" "}`)); got.Model != "gpt-env-1" {
		t.Fatalf("%+v", got)
	}
	if f.checked[len(f.checked)-1] != "gpt-env-1" {
		t.Fatal(f.checked)
	}
	// Without the AI check in the build there is no model to change or show.
	m.Judge = nil
	bare := AppHandler(m)
	if w := put(bare, cookie, `{"model":"gpt-7-mini"}`); w.Code != 409 || codeOf(w) != "web.ai_unavailable" {
		t.Fatal(w.Code, w.Body.String())
	}
	if model, ok := sessionModel(bare, ""); ok {
		t.Fatal("a model without the AI check:", model)
	}
}

// With the budget spent, the card says so, with the budget, once a scraper
// found no room.
func TestAICardShowsAUsedUpBudget(t *testing.T) {
	s := testStore(t)
	f := newFakeOpenAI(t)
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	judge := aiJudge(s, f, "")
	m.Judge = judge
	h := adminHandler(t, m)
	if err := s.SaveAIKey(t.Context(), goodKey, time.Now()); err != nil {
		t.Fatal(err)
	}
	day := ai.Day(time.Now())
	if ok, err := s.ReserveAI(t.Context(), ai.PurposeScam, day, 1_149_000, 1_150_000); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.SettleAI(t.Context(), ai.Settlement{Purpose: ai.PurposeScam, Day: day, Reserved: 1_149_000, Cost: 1_149_000, Calls: 1150}); err != nil {
		t.Fatal(err)
	}
	if judge.Usable(t.Context()) {
		t.Fatal("usable with the budget spent")
	}
	got := aiStatusOf(t, apiRequest(h, "GET", "/api/ai", "", "", ""))
	if got.PauseReason != "budget" || got.LastError != "het dagbudget is op" || got.CallsToday != 1150 || got.SpentToday != 1_149_000 || got.Budget != 1_150_000 {
		t.Fatalf("%+v", got)
	}
	if !time.UnixMilli(got.PausedUntilMS).Equal(ai.NextMidnight(time.Now())) {
		t.Fatal("paused until", time.UnixMilli(got.PausedUntilMS))
	}
}
