package scam

import (
	"context"
	"errors"
	"strings"
	"testing"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
)

// modelStore is a JudgeStore that only knows the model an admin chose.
type modelStore struct {
	JudgeStore
	model string
	err   error
}

func (s modelStore) AIModel(context.Context) (string, error) { return s.model, s.err }

func TestCurrentModel(t *testing.T) {
	down := errors.New("database down")
	for _, tc := range []struct {
		name, env string
		store     modelStore
		want      string
		err       error
	}{
		{"no choice, no AI_MODEL", "", modelStore{}, DefaultScamModel, nil},
		{"no choice", "gpt-env-1", modelStore{}, "gpt-env-1", nil},
		{"the admin's choice", "gpt-env-1", modelStore{model: "gpt-7-mini"}, "gpt-7-mini", nil},
		// A check doesn't stop over it: it runs on the default.
		{"unreadable choice", "gpt-env-1", modelStore{model: "gpt-7-mini", err: down}, "gpt-env-1", down},
	} {
		t.Run(tc.name, func(t *testing.T) {
			judge := NewAPIJudge(tc.store, ai.Config{}, tc.env)
			if got, err := judge.CurrentModel(t.Context()); got != tc.want || err != tc.err {
				t.Fatalf("CurrentModel() = %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestValidModel(t *testing.T) {
	for in, want := range map[string]string{
		"gpt-6-luna": "gpt-6-luna", "  o5-mini\t": "o5-mini", "gpt-5.1-codex": "gpt-5.1-codex", "ft:gpt-7:org_1": "ft:gpt-7:org_1",
		"": "", "   ": "", strings.Repeat("a", 64): strings.Repeat("a", 64),
	} {
		if got, err := ValidModel(in); got != want || err != nil {
			t.Errorf("ValidModel(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"-gpt", ".gpt", "gpt 7", "gpt/7", "gpt-7?", "gpt\n7", "gpt-é", strings.Repeat("a", 65)} {
		_, err := ValidModel(in)
		if e, ok := errors.AsType[*i18n.Error](err); !ok || e.Key != "web.ai_model_invalid" {
			t.Errorf("ValidModel(%q) error = %v, want web.ai_model_invalid", in, err)
		}
	}
}
