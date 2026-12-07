package main

import (
	"strings"
	"testing"

	"marktplaats-monitor/internal/store"
)

// The email budget (#106): 40 and 90 by default, both 0 for none, and
// nothing that would let more through than meant.
func TestMailBudgetFromEnv(t *testing.T) {
	for _, c := range []struct {
		hour, day string
		want      store.MailBudget
		err       string
	}{
		{"", "", store.MailBudget{Hour: 40, Day: 90}, ""},
		{"10", "200", store.MailBudget{Hour: 10, Day: 200}, ""},
		{"0", "0", store.MailBudget{}, ""},
		{"0", "", store.MailBudget{}, "both above 0"},
		{"-1", "", store.MailBudget{}, "MAIL_BUDGET_HOUR must be"},
		{"", "veel", store.MailBudget{}, "MAIL_BUDGET_DAY must be"},
		{"50", "40", store.MailBudget{}, "can't be below"},
		// Every group gets at least one email.
		{"2", "2", store.MailBudget{Hour: 2, Day: 2}, ""},
		{"1", "50", store.MailBudget{}, "2 or more"},
		{"", "9999999999", store.MailBudget{}, "from 0 to 100000"},
	} {
		t.Setenv("MAIL_BUDGET_HOUR", c.hour)
		t.Setenv("MAIL_BUDGET_DAY", c.day)
		got, err := mailBudgetFromEnv()
		if c.err == "" && (err != nil || got != c.want) {
			t.Errorf("%q %q: %+v %v", c.hour, c.day, got, err)
		}
		if c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%q %q: %v", c.hour, c.day, err)
		}
	}
}
