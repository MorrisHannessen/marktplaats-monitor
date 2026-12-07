package scam

import (
	"testing"
)

func TestJudgeFromEnv(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	const prices = "gpt-6-luna=0.10/0.50;gpt-old-1=0.10/0.50;gpt-new-1=0.10/0.50"
	for _, tc := range []struct {
		name   string
		values map[string]string
		model  string
	}{
		{"nothing set", map[string]string{}, DefaultScamModel},
		{"the old name, for one release", map[string]string{"CHATGPT_MODEL": "gpt-old-1", "AI_PRICES": prices}, "gpt-old-1"},
		{"AI_MODEL goes first", map[string]string{"AI_MODEL": " gpt-new-1 ", "CHATGPT_MODEL": "gpt-old-1", "AI_PRICES": prices}, "gpt-new-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, err := JudgeFromEnv(nil, env(tc.values))
			if err != nil || j.DefaultModel() != tc.model || j.Budget.Daily != 1_000_000 || j.Budget.Purpose != "scam" {
				t.Fatalf("%v %v", j, err)
			}
		})
	}
	// What isn't valid stops the start.
	for name, values := range map[string]map[string]string{
		"a model that isn't a name": {"AI_MODEL": "gpt 7"},
		"an old name that isn't":    {"CHATGPT_MODEL": "-gpt"},
		"a key as the model":        {"AI_MODEL": "sk-proj-abc"},
		"a price of nothing":        {"AI_PRICES": "gpt-6-luna=0/0"},
		"a budget of nothing":       {"AI_DAILY_BUDGET_USD": "0"},
		"an absurd price":           {"AI_PRICES": "gpt-6-luna=5e13/1"},
		"http to elsewhere":         {"AI_BASE_URL": "http://example.com/v1"},
		// A Codex-only model left in CHATGPT_MODEL would turn the AI off silently.
		"a default model without a price": {"CHATGPT_MODEL": "gpt-codex-only"},
		"a budget below one check":        {"AI_DAILY_BUDGET_USD": "0.001"},
	} {
		if _, err := JudgeFromEnv(nil, env(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
