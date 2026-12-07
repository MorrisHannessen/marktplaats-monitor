package monitor

import (
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

// A switch in the Koopregels is told (#83): paying without a yes on, and a
// notice from before the switches were in it still reads.
func TestRulesNoticeTellsTheSwitches(t *testing.T) {
	got := limitNoticeText(i18n.NL, "rules", []byte(`{"mode_before":"ask","mode":"ask","pay_before":false,"pay":true,"bid_before":true,"bid":true}`), "PS5")
	if !strings.Contains(got, "betalen zonder jouw ja aan") || strings.Contains(got, "bieden") {
		t.Fatalf("%q", got)
	}
	old := limitNoticeText(i18n.NL, "rules", []byte(`{"mode_before":"ask","mode":"auto"}`), "PS5")
	if !strings.Contains(old, "PS5") || strings.Contains(old, "betalen") {
		t.Fatalf("%q", old)
	}
}
