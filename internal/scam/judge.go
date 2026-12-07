package scam

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// aiMaxOutputTokens caps an answer. On the Responses API it includes the
// reasoning tokens, and a cut-off answer is billed and gives nothing, so it
// leaves room: the unused part of the reservation comes back at settle.
const aiMaxOutputTokens = 4000

// schemaJSON is the answer schema as sent, counted in the input estimate.
var schemaJSON = func() string {
	b, _ := json.Marshal(scamSchema)
	return string(b)
}()

// typicalCase is what a check with three photos reserves, for Usable.
var typicalCase = ai.EstimateTokens(strings.Repeat(" ", 16000)+ScamSystemPrompt+schemaJSON, PhotoAIImages)

// The waits after an answer that couldn't be used (cut off, refused, not the
// schema) for that listing alone: 1 hour, then 6, then a day.
var answerBackoff = []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour}

// errAnswer is an answer that was billed but couldn't be used. It belongs to
// one listing: it pauses that listing, not the AI.
type errAnswer struct{ msg string }

func (e errAnswer) Error() string { return e.msg }

// ErrAIChecksPaused: a pause is running; the AI card says why.
var ErrAIChecksPaused = i18n.E("ai.paused")

// JudgeStore keeps the key, the spend and the pause of the AI check, shared by
// every process; *store.Store is the real one.
type JudgeStore interface {
	ai.KeySource
	ai.UsageStore
	// AIPause returns until when AI checks are paused and why (a note).
	AIPause(ctx context.Context) (time.Time, string, error)
	// PauseAI pauses until until for reason, unless a pause runs longer
	// already: a shorter one never replaces it.
	PauseAI(ctx context.Context, now, until time.Time, reason error) error
	// ClearAIPause ends a pause that has run out.
	ClearAIPause(ctx context.Context, now time.Time) error
	// ResumeAI ends a pause now, unless it is for the budget: only room in the
	// budget ends that one.
	ResumeAI(ctx context.Context) error
	// EndBudgetPause ends a pause for the budget.
	EndBudgetPause(ctx context.Context) error
	// AIModel returns the model an admin chose, or "" for none.
	AIModel(ctx context.Context) (string, error)
}

// APIJudge runs the check on OpenAI's API with the admin's key, inside the
// scam budget. It pauses after a failed call: until midnight when the budget,
// OpenAI's spend limit or the key is the problem, 15 minutes otherwise. The
// pause is kept in the store, so it holds for every scraper and the web app
// can show it.
type APIJudge struct {
	Client *ai.Client
	Budget *ai.Budget
	Store  JudgeStore
	Model  string // The default: AI_MODEL, or DefaultScamModel. An admin's choice goes first (CurrentModel).
	Now    func() time.Time

	mu     sync.Mutex
	failed map[string]listingFailure // per listing and price (ScamCase.Key), in this process
}

type listingFailure struct {
	tries int
	until time.Time
}

// NewAPIJudge builds the judge from the AI settings.
func NewAPIJudge(store JudgeStore, cfg ai.Config, model string) *APIJudge {
	if model == "" {
		model = DefaultScamModel
	}
	j := &APIJudge{Store: store, Model: model}
	j.Client = &ai.Client{HTTP: &http.Client{}, Base: cfg.BaseURL, Keys: store, Prices: cfg.Prices}
	j.Budget = &ai.Budget{Purpose: ai.PurposeScam, Daily: cfg.ScamBudget, Store: store, Now: j.now}
	return j
}

// JudgeFromEnv builds the judge from the environment: ai.ConfigFromEnv, and
// AI_MODEL as the default model. CHATGPT_MODEL still counts for one release.
func JudgeFromEnv(store JudgeStore, getenv func(string) string) (*APIJudge, error) {
	cfg, err := ai.ConfigFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(getenv("AI_MODEL"))
	if model == "" {
		model = strings.TrimSpace(getenv("CHATGPT_MODEL"))
	}
	if model, err = ValidModel(model); err != nil {
		return nil, fmt.Errorf("AI_MODEL: %w", err)
	}
	j := NewAPIJudge(store, cfg, model)
	// The default model needs a price, or no check could ever go out; and the
	// budget must hold at least one check.
	price, err := j.Client.Price(j.DefaultModel())
	if err != nil {
		return nil, fmt.Errorf("AI_PRICES has no price for the default model %s (AI_MODEL, or CHATGPT_MODEL): add it, or set AI_MODEL to a priced model", j.DefaultModel())
	}
	if one := price.MicroUSD(typicalCase, aiMaxOutputTokens); cfg.ScamBudget < one {
		return nil, fmt.Errorf("AI_DAILY_BUDGET_USD is below one check (about $%.4f with %s)", float64(one)/1e6, j.DefaultModel())
	}
	return j, nil
}

func (j *APIJudge) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

// CurrentModel is the model the next check uses: the one an admin chose,
// otherwise Model. It is read for every check, so a new choice reaches every
// scraper without a restart. When the store can't say, it returns Model and
// the error.
func (j *APIJudge) CurrentModel(ctx context.Context) (string, error) {
	model, err := j.Store.AIModel(ctx)
	if err != nil || model == "" {
		return j.DefaultModel(), err
	}
	return model, nil
}

// DefaultModel is the model while an admin chose none: AI_MODEL, or
// DefaultScamModel.
func (j *APIJudge) DefaultModel() string {
	if j.Model == "" {
		return DefaultScamModel
	}
	return j.Model
}

// Ready is true once an admin saved a key that opens.
func (j *APIJudge) Ready(ctx context.Context) bool {
	_, err := j.Store.AIKey(ctx)
	return err == nil
}

// Usable is true when a check can run now.
func (j *APIJudge) Usable(ctx context.Context) bool {
	if !j.Ready(ctx) {
		return false
	}
	model, _ := j.CurrentModel(ctx)
	price, err := j.Client.Price(model)
	if err != nil {
		return false
	}
	now := j.now()
	until, _, err := j.Store.AIPause(ctx)
	if err != nil || now.Before(until) {
		return false
	}
	typical := price.MicroUSD(typicalCase, aiMaxOutputTokens)
	day := ai.Day(now)
	used, err := j.Budget.On(ctx, day)
	if err != nil {
		return false
	}
	if used.Cost+used.Reserved+typical <= j.Budget.Daily {
		return true
	}
	j.budgetFull(ctx, &ai.BudgetError{Day: day, Amount: typical}, used)
	return false
}

// budgetFull pauses until the end of the full day when what's already spent
// on it leaves no room: the budget is used up, so the pause, the card and the
// notice say so. When calls still in flight hold the room, nothing pauses:
// they may settle for less, and this round only skips.
func (j *APIJudge) budgetFull(ctx context.Context, full *ai.BudgetError, used ai.Usage) {
	if used.Cost+full.Amount <= j.Budget.Daily {
		return
	}
	if err := j.Store.PauseAI(ctx, j.now(), ai.DayEnd(full.Day), full); err != nil {
		slog.Warn("AI budget pause", "error", err)
	}
}

// Waiting is true while a listing at its price waits after an answer that
// couldn't be used, so no photos are fetched for it.
func (j *APIJudge) Waiting(p marktplaats.Product) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	f, ok := j.failed[caseKey(p)]
	return ok && j.now().Before(f.until)
}

// failedAnswer starts or lengthens a listing's wait.
func (j *APIJudge) failedAnswer(key string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failed == nil {
		j.failed = map[string]listingFailure{}
	}
	f := j.failed[key]
	f.until = j.now().Add(answerBackoff[min(f.tries, len(answerBackoff)-1)])
	f.tries++
	j.failed[key] = f
	// Forget waits long over, so the map stays small.
	for k, old := range j.failed {
		if j.now().Sub(old.until) > 24*time.Hour {
			delete(j.failed, k)
		}
	}
}

// admit refuses a check, or its retry, while the checks are paused: another
// scraper may have paused them meanwhile.
func (j *APIJudge) admit(ctx context.Context) error {
	until, _, err := j.Store.AIPause(ctx)
	if err != nil {
		return err
	}
	if j.now().Before(until) {
		return ErrAIChecksPaused
	}
	return nil
}

func (j *APIJudge) JudgeScam(ctx context.Context, c ScamCase) (AICheck, error) {
	if err := j.admit(ctx); err != nil {
		return AICheck{}, err
	}
	out, err := j.judge(ctx, c)
	var full *ai.BudgetError
	var answer errAnswer
	switch {
	case err == nil:
		// A pause another scraper set meanwhile stays. The verdict is paid for:
		// a store hiccup here doesn't throw it away.
		if pauseErr := j.Store.ClearAIPause(context.WithoutCancel(ctx), j.now()); pauseErr != nil {
			slog.Warn("AI pause not cleared", "error", pauseErr)
		}
	case ctx.Err() != nil, errors.Is(err, ErrAIChecksPaused), errors.Is(err, ai.ErrKeyReplaced),
		errors.Is(err, ai.ErrNoKey), errors.Is(err, ai.ErrKeyUnreadable):
		// Stopping, already paused, or nothing to check with: no new pause.
	case errors.As(err, &answer):
		// This listing's answer, not the AI: only this listing waits.
		j.failedAnswer(c.Key)
	case errors.As(err, &full):
		used, usedErr := j.Budget.On(ctx, full.Day)
		if usedErr != nil {
			return out, errors.Join(err, usedErr)
		}
		j.budgetFull(ctx, full, used)
	case errors.Is(err, ai.ErrSpendLimit), errors.Is(err, ai.ErrBadKey):
		if pauseErr := j.Store.PauseAI(ctx, j.now(), ai.NextMidnight(j.now()), err); pauseErr != nil {
			return out, errors.Join(err, pauseErr)
		}
	default:
		if pauseErr := j.Store.PauseAI(ctx, j.now(), j.now().Add(aiCheckPause), err); pauseErr != nil {
			return out, errors.Join(err, pauseErr)
		}
	}
	return out, err
}

// Paused reports a pause (zero when there is none) and why the last check
// failed, as a note.
func (j *APIJudge) Paused(ctx context.Context) (time.Time, string, error) {
	until, reason, err := j.Store.AIPause(ctx)
	if err != nil || !j.now().Before(until) {
		return time.Time{}, reason, err
	}
	return until, reason, nil
}

// Resume ends a pause, after a new key or model; a budget pause stays.
func (j *APIJudge) Resume(ctx context.Context) error {
	return j.Store.ResumeAI(ctx)
}

// EndBudgetPause ends a pause for the budget when the budget has room again,
// such as after AI_DAILY_BUDGET_USD was raised. The web app and the scrapers
// run it when they start.
func (j *APIJudge) EndBudgetPause(ctx context.Context) error {
	model, _ := j.CurrentModel(ctx)
	price, err := j.Client.Price(model)
	if err != nil {
		return nil
	}
	room, err := j.Budget.Room(ctx, price.MicroUSD(typicalCase, aiMaxOutputTokens))
	if err != nil || !room {
		return err
	}
	return j.Store.EndBudgetPause(ctx)
}

func (j *APIJudge) judge(ctx context.Context, c ScamCase) (AICheck, error) {
	data, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return AICheck{}, err
	}
	content := []map[string]any{}
	for i, photo := range c.Photos {
		content = append(content,
			map[string]any{"type": "input_text", "text": fmt.Sprintf("Photo %d of the listing:", i+1)},
			map[string]any{"type": "input_image", "image_url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(photo), "detail": "auto"})
	}
	text := "<listing_data>\n" + string(data) + "\n</listing_data>"
	content = append(content, map[string]any{"type": "input_text", "text": text})
	model, err := j.CurrentModel(ctx)
	if err != nil {
		// The check still runs, on the default model.
		slog.Warn("AI check: cannot read the chosen model", "model", model, "error", err)
	}
	ctx, cancel := context.WithTimeout(ctx, aiCheckTimeout)
	defer cancel()
	response, err := j.Client.Run(ctx, j.Budget, ai.Request{
		Body: map[string]any{
			"instructions": ScamSystemPrompt,
			"input":        []any{map[string]any{"role": "user", "content": content}},
			"reasoning":    map[string]any{"effort": "medium"},
			"store":        false,
			"text": map[string]any{"format": map[string]any{
				"type": "json_schema", "name": "scam_check", "schema": scamSchema, "strict": true,
			}},
		},
		Model: model, MaxOutputTokens: aiMaxOutputTokens,
		InputTokens: ai.EstimateTokens(ScamSystemPrompt+schemaJSON+text, len(c.Photos)),
		Admit:       j.admit,
	})
	if err != nil {
		return AICheck{}, err
	}
	switch response.Status {
	case "completed":
	case "incomplete":
		if response.IncompleteDetails != nil && response.IncompleteDetails.Reason == "max_output_tokens" {
			return AICheck{}, errAnswer{"AI answer was cut off"}
		}
		return AICheck{}, errAnswer{"AI answer was incomplete"}
	default:
		return AICheck{}, errAnswer{"AI answer " + safeStatus(response.Status)}
	}
	answer, refused := response.Text()
	if refused {
		return AICheck{}, errAnswer{"the AI declined the check"}
	}
	var raw struct {
		Percent    int      `json:"scam_percent"`
		Verdict    string   `json:"verdict"`
		Summary    string   `json:"summary"`
		Reasons    []string `json:"reasons"`
		AIWritten  bool     `json:"description_ai_written"`
		OddDetails []string `json:"odd_details"`
	}
	if err := json.Unmarshal([]byte(answer), &raw); err != nil {
		return AICheck{}, errAnswer{"AI answer was not valid JSON"}
	}
	if response.Model != "" {
		model = response.Model
	}
	// The AI's words may repeat what a seller wrote: links and contact
	// details go before they reach an alert (#114).
	return CleanAICheck(AICheck{Percent: min(max(raw.Percent, 0), 100), Verdict: raw.Verdict, Summary: raw.Summary, Reasons: raw.Reasons,
		AIWritten: raw.AIWritten, OddDetails: raw.OddDetails, Model: model, CheckedMS: j.now().UnixMilli()}), nil
}

// safeStatus keeps a status word short and plain for the pause note.
func safeStatus(s string) string {
	if len(s) > 20 || strings.ContainsFunc(s, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r == '_') }) {
		return "unknown"
	}
	return s
}
