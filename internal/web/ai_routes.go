package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// AIStatus is what the AI scam check card (Profiel → Koppelingen) shows. Money
// is in millionths of a dollar.
type AIStatus struct {
	Available    bool   `json:"available"`
	Key          string `json:"key"`           // none, saved or unreadable (saved with an app key this server lacks)
	KeyHint      string `json:"key_hint"`      // the key's last 4 characters
	Model        string `json:"model"`         // What the checks use: the admin's choice, else DefaultModel.
	DefaultModel string `json:"default_model"` // AI_MODEL, or gpt-6-luna: the model while there is no choice.
	Priced       bool   `json:"priced"`        // AI_PRICES has the model; without it no call goes out.
	Budget       int64  `json:"budget_micro_usd"`
	CallsToday   int64  `json:"calls_today"`
	SpentToday   int64  `json:"spent_today_micro_usd"` // calls still running included
	CallsMonth   int64  `json:"calls_month"`
	SpentMonth   int64  `json:"spent_month_micro_usd"`
	LastCheckMS  int64  `json:"last_check_ms"`
	// PausedUntilMS is set while the checks are paused; PauseReason says why:
	// budget, spend_limit, bad_key or error. LastError is the reason in words.
	PausedUntilMS int64  `json:"paused_until_ms"`
	PauseReason   string `json:"pause_reason"`
	LastError     string `json:"last_error"`
}

// aiModel keeps the model of the AI check for GET /api/session, which the
// public homepage asks on every visit, so each web copy asks Postgres at most
// every 30 seconds. The copy that saves a new model forgets it at once; the
// others show the new one within 30 seconds.
type aiModel struct {
	judge *scam.APIJudge // nil without the AI check: then there is no model
	mu    sync.Mutex
	model string
	until time.Time
	saves int // forget counts up, so a read from before a save isn't kept
}

const aiModelFor = 30 * time.Second

func newAIModel(manager *monitor.Manager) *aiModel {
	judge, _ := manager.Judge.(*scam.APIJudge)
	return &aiModel{judge: judge}
}

// current is the model the checks use, or "" without the AI check. When
// Postgres can't say, it is the last model read, else the default, and the
// next call asks again.
func (m *aiModel) current(ctx context.Context) string {
	if m == nil || m.judge == nil {
		return ""
	}
	now := time.Now()
	m.mu.Lock()
	model, fresh, saves := m.model, now.Before(m.until), m.saves
	m.mu.Unlock()
	if fresh {
		return model
	}
	// The homepage doesn't wait long for its example.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	read, err := m.judge.CurrentModel(ctx)
	if err != nil {
		return cmp.Or(model, read)
	}
	m.mu.Lock()
	if m.saves == saves {
		m.model, m.until = read, now.Add(aiModelFor)
	}
	m.mu.Unlock()
	return read
}

func (m *aiModel) forget() {
	m.mu.Lock()
	m.saves++
	m.until = time.Time{}
	m.mu.Unlock()
}

// keyError says in words why OpenAI refused a key, without OpenAI's message,
// which can quote the key.
func keyError(err error, model string) (int, error) {
	var apiErr *ai.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return 400, i18n.E("web.ai_key_invalid")
		case http.StatusForbidden:
			return 400, i18n.E("web.ai_key_forbidden")
		case http.StatusNotFound:
			return 400, i18n.E("web.ai_key_no_model", model)
		}
	}
	return 502, i18n.E("web.ai_unreachable")
}

// validKey trims a pasted key and checks that it looks like an OpenAI project
// or user key. An admin key would manage the whole organization: refused.
func validKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if strings.HasPrefix(key, "sk-admin-") {
		return "", i18n.E("web.ai_key_admin")
	}
	if !strings.HasPrefix(key, "sk-") || len(key) < 20 || len(key) > 300 || strings.ContainsFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) {
		return "", i18n.E("web.ai_key_shape")
	}
	return key, nil
}

func registerAIRoutes(rt *routes, manager *monitor.Manager, models *aiModel) {
	judge, _ := manager.Judge.(*scam.APIJudge)
	status := func(r *http.Request) (AIStatus, error) {
		out := AIStatus{Available: judge != nil}
		if judge == nil {
			return out, nil
		}
		ctx := r.Context()
		out.DefaultModel = judge.DefaultModel()
		model, err := judge.CurrentModel(ctx)
		if err != nil {
			return out, err
		}
		out.Model = model
		_, priceErr := judge.Client.Price(model)
		out.Priced = priceErr == nil
		if out.Key, out.KeyHint, err = manager.Store.AIKeyState(ctx); err != nil {
			return out, err
		}
		out.Budget = judge.Budget.Daily
		today, err := judge.Budget.Today(ctx)
		if err != nil {
			return out, err
		}
		out.CallsToday, out.SpentToday = today.Calls, today.Cost+today.Reserved
		month, err := judge.Budget.Month(ctx)
		if err != nil {
			return out, err
		}
		out.CallsMonth, out.SpentMonth = month.Calls, month.Cost+month.Reserved
		stats, err := manager.Store.Queries.AICheckStats(ctx, time.Now())
		if err != nil {
			return out, err
		}
		if stats.LastCheckedAt.After(time.Unix(0, 0)) {
			out.LastCheckMS = stats.LastCheckedAt.UnixMilli()
		}
		paused, reason, note, err := manager.Store.AIPauseInfo(ctx)
		if err != nil {
			return out, err
		}
		if paused.After(time.Now()) {
			out.PausedUntilMS, out.PauseReason = paused.UnixMilli(), reason
		}
		out.LastError = store.NoteText(i18n.FromRequest(r), note)
		return out, nil
	}
	write := func(w http.ResponseWriter, r *http.Request) {
		out, err := status(r)
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		writeJSON(w, out)
	}
	unavailable := func(w http.ResponseWriter, r *http.Request) bool {
		if judge == nil {
			apiError(w, r, 409, i18n.E("web.ai_unavailable"))
			return true
		}
		return false
	}
	rt.admin("GET /api/ai", write)
	// Checks the key with OpenAI, then seals and saves it. The key never goes
	// back out: the answer has only its last 4 characters.
	rt.admin("PUT /api/ai/key", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			APIKey string `json:"api_key"`
		}
		if !readBody(w, r, &in) || unavailable(w, r) {
			return
		}
		key, err := validKey(in.APIKey)
		if err != nil {
			apiError(w, r, 400, err)
			return
		}
		model, err := judge.CurrentModel(r.Context())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if err := judge.Client.CheckKey(r.Context(), key, model); err != nil {
			status, failed := keyError(err, model)
			apiError(w, r, status, failed)
			return
		}
		if err := manager.Store.SaveAIKey(r.Context(), key, time.Now()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		// A pause over the old key ends; one for the budget stays.
		if err := judge.Resume(r.Context()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		write(w, r)
	})
	// Removes the key: checks fall back to the rules.
	rt.admin("POST /api/ai/key/delete", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) || unavailable(w, r) {
			return
		}
		if err := manager.Store.DeleteAIKey(r.Context()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if err := judge.Resume(r.Context()); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		write(w, r)
	})
	// Sets the model of the AI check; empty goes back to the default. Every
	// scraper uses it from its next check. Only a model with a price in
	// AI_PRICES, so the budget counts right, and one the saved key may use. A
	// new model ends a pause, which may be about the old one; not one for the
	// budget.
	rt.admin("PUT /api/ai/model", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model *string `json:"model"`
		}
		if !readBody(w, r, &in) || unavailable(w, r) {
			return
		}
		if in.Model == nil {
			apiError(w, r, 400, i18n.E("web.ai_model_invalid"))
			return
		}
		model, err := scam.ValidModel(*in.Model)
		if err != nil {
			apiError(w, r, 400, err)
			return
		}
		next := cmp.Or(model, judge.DefaultModel())
		if _, err := judge.Client.Price(next); err != nil {
			apiError(w, r, 400, i18n.E("web.ai_model_no_price", next))
			return
		}
		before, err := judge.CurrentModel(r.Context())
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		key, err := manager.Store.AIKey(r.Context())
		switch {
		case err == nil:
			if err := judge.Client.CheckKey(r.Context(), key, next); err != nil {
				status, failed := keyError(err, next)
				apiError(w, r, status, failed)
				return
			}
		case !errors.Is(err, ai.ErrNoKey) && !errors.Is(err, ai.ErrKeyUnreadable):
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		if err := manager.Store.SetAIModel(r.Context(), model); err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		models.forget()
		if next != before {
			if err := judge.Resume(r.Context()); err != nil {
				apiError(w, r, 500, i18n.E("web.something_wrong"))
				return
			}
		}
		write(w, r)
	})
	rt.admin("POST /api/ai/test", func(w http.ResponseWriter, r *http.Request) {
		if !emptyBody(w, r) {
			return
		}
		// It goes to the chat of the admin who asks.
		account, _ := accountFrom(r)
		chat, err := manager.Store.TelegramAlertChat(r.Context(), account.ID)
		if errors.Is(err, store.ErrNoTelegramChat) {
			apiError(w, r, 409, err)
			return
		}
		if err != nil {
			apiError(w, r, 500, i18n.E("web.something_wrong"))
			return
		}
		t, err := manager.Telegram()
		if err != nil {
			apiError(w, r, 503, i18n.E("telegram.no_bot"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var j scam.ScamJudge
		if judge != nil {
			j = judge
		}
		text := monitor.ScamTestAlert(ctx, j, i18n.FromRequest(r))
		err = t.ForChat(chat).Send(ctx, text)
		if status, failed := afterChatSend(r, manager.Store, chat, err); failed != nil {
			apiError(w, r, status, failed)
			return
		}
		writeJSON(w, map[string]string{"status": i18n.T(i18n.FromRequest(r), "web.ai_test_sent")})
	})
}
