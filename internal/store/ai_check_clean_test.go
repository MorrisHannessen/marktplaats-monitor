package store

import (
	"strings"
	"testing"

	"marktplaats-monitor/internal/db"
)

// A check stored before #114 is read back without links or contact details.
func TestAStoredAICheckIsReadClean(t *testing.T) {
	c := aiCheckFrom(db.AICheck{Summary: "Pay at https://x.nl", Reasons: []string{"see wa.me/316", "a", "b", "c", "d", "e"}, OddDetails: []string{"call 0612345678"}})
	all := c.Summary + strings.Join(c.Reasons, " ") + strings.Join(c.OddDetails, " ")
	for _, leak := range []string{"x.nl", "wa.me", "0612345678"} {
		if strings.Contains(all, leak) {
			t.Errorf("%q was read back", leak)
		}
	}
	if len(c.Reasons) != 5 {
		t.Errorf("%d reasons", len(c.Reasons))
	}
}
