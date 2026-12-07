package store

import (
	"encoding/json"
	"log/slog"

	"marktplaats-monitor/internal/config"
)

// The Koopregels (#76) a negotiation runs with, kept on it as JSON: what
// json.Marshal makes of the parsed rules, never a copy of the product's raw
// column, so a product that never saved its rules or a field this build
// doesn't know can't slip in. This is the only place that turns them into
// JSON and back.

// rulesSnapshot is the JSON a negotiation keeps of rules. Rules that aren't
// valid are refused here, so a caller's mistake fails at once instead of
// reading as off later.
func rulesSnapshot(rules config.BuyRules) ([]byte, error) {
	if err := rules.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(rules)
}

// readRules reads a negotiation's rules. Rules this build can't read (a newer
// version after a rollback, or bad data) read as off, which acts on nothing,
// said loudly.
func readRules(negotiation string, b []byte) config.BuyRules {
	rules, err := config.ReadBuyRules(b)
	if err != nil {
		slog.Warn("a negotiation's buying rules can't be read by this build; they count as off", "negotiation_id", negotiation, "error", err)
	}
	return rules
}
