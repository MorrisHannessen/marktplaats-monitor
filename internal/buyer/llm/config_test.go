package llm

import (
	"testing"

	"marktplaats-monitor/internal/ai"
)

func TestFromEnv(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	m, err := FromEnv(&mem{}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if m.Model != DefaultModel || m.Budget.Purpose != ai.PurposeBuyer || m.Budget.Daily != 1_000_000 {
		t.Fatalf("defaults: %s %s %d", m.Model, m.Budget.Purpose, m.Budget.Daily)
	}
	m, err = FromEnv(&mem{}, env(map[string]string{"AI_BUYER_DAILY_BUDGET_USD": "0.25", "AI_DAILY_BUDGET_USD": "5"}))
	if err != nil || m.Budget.Daily != 250_000 {
		t.Fatalf("the buyer's own budget: %v %v", m, err)
	}
	for name, kv := range map[string]map[string]string{
		"unpriced model": {"AI_BUYER_MODEL": "gpt-9-huge"},
		"a key as model": {"AI_BUYER_MODEL": "sk-proj-abc"},
		"zero budget":    {"AI_BUYER_DAILY_BUDGET_USD": "0"},
		"tiny budget":    {"AI_BUYER_DAILY_BUDGET_USD": "0.000001"},
		"bad budget":     {"AI_BUYER_DAILY_BUDGET_USD": "1e9"},
	} {
		if _, err := FromEnv(&mem{}, env(kv)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
