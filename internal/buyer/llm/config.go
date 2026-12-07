package llm

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/scam"
)

// Store is what the buyer's model needs from the database: #32's key and the
// shared ai_usage table.
type Store interface {
	ai.KeySource
	ai.UsageStore
}

// typicalStep is about what one step costs at most: the instructions, the
// tools and a thread of a few messages.
const typicalStep = 6000

// AttemptTimeout bounds one request to OpenAI, and CallTimeout the call with
// its retry: well inside the worker's two-minute claim, so a slow answer
// never outlives the claim and lets another worker decide the same step.
const (
	AttemptTimeout = 40 * time.Second
	CallTimeout    = 90 * time.Second
)

// FromEnv builds the buyer's model from the environment: AI_BASE_URL and
// AI_PRICES as the scam check, AI_BUYER_MODEL (default DefaultModel) and
// AI_BUYER_DAILY_BUDGET_USD (default buyer.DefaultDailyBudgetUSD). It refuses
// a model without a price and a budget below one step, as the scam check does.
func FromEnv(store Store, getenv func(string) string) (*Model, error) {
	cfg, err := ai.ConfigFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	daily, err := ai.BudgetFromEnv(getenv, "AI_BUYER_DAILY_BUDGET_USD", buyer.DefaultDailyBudgetUSD)
	if err != nil {
		return nil, err
	}
	perAccount, err := ai.BudgetFromEnv(getenv, "AI_BUYER_ACCOUNT_DAILY_USD", buyer.DefaultAccountDailyUSD)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(getenv("AI_BUYER_MODEL"))
	if model == "" {
		model = DefaultModel
	}
	if model, err = scam.ValidModel(model); err != nil {
		return nil, fmt.Errorf("AI_BUYER_MODEL: %w", err)
	}
	price, ok := cfg.Prices[model]
	if !ok {
		return nil, fmt.Errorf("AI_BUYER_MODEL %s has no price in AI_PRICES", model)
	}
	if one := price.MicroUSD(typicalStep, MaxOutputTokens); daily < one {
		return nil, fmt.Errorf("AI_BUYER_DAILY_BUDGET_USD is below one step (about $%.4f with %s)", float64(one)/1e6, model)
	} else if perAccount < one {
		return nil, fmt.Errorf("AI_BUYER_ACCOUNT_DAILY_USD is below one step (about $%.4f with %s)", float64(one)/1e6, model)
	}
	return &Model{
		Client:     &ai.Client{HTTP: &http.Client{Timeout: AttemptTimeout}, Base: cfg.BaseURL, Keys: store, Prices: cfg.Prices},
		Budget:     &ai.Budget{Purpose: ai.PurposeBuyer, Daily: daily, Store: store},
		AccountDay: perAccount,
		Model:      model,
	}, nil
}
