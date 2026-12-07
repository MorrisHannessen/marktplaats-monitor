package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/db"
)

// BuyerPause is when the buyer agent may call the model again, and why not
// before: its own pause (budget or error), or the scam check's pause when that
// is for what both share, the key (bad_key) or OpenAI's limit (spend_limit).
// The scam check's budget and plain-error pauses don't stop the buyer.
func (s *Store) BuyerPause(ctx context.Context) (until time.Time, reason, note string, err error) {
	row, err := s.Queries.BuyerPause(ctx)
	if err != nil {
		return time.Time{}, "", "", err
	}
	if row.BuyerPausedUntil != nil {
		until, reason, note = *row.BuyerPausedUntil, row.BuyerPauseReason, row.BuyerLastError
	}
	shared, sharedReason, sharedNote, err := s.AIPauseInfo(ctx)
	if err != nil {
		return time.Time{}, "", "", err
	}
	if (sharedReason == "bad_key" || sharedReason == "spend_limit") && shared.After(until) {
		until, reason, note = shared, sharedReason, sharedNote
	}
	return until, reason, note, nil
}

// PauseBuyer pauses the buyer agent until until for reason, unless it is
// paused longer already. A refused key and OpenAI's limit pause the shared
// key's pause, so the scam check stops too; the buyer's budget and other
// failures pause only the buyer.
func (s *Store) PauseBuyer(ctx context.Context, now, until time.Time, reason error) error {
	switch r := PauseReason(reason); r {
	case "bad_key", "spend_limit":
		return s.PauseAI(ctx, now, until, reason)
	default:
		return s.Queries.PauseBuyer(ctx, db.PauseBuyerParams{PausedUntil: &until, Now: now, Reason: r, LastError: NoteOf(reason)})
	}
}

// ClearBuyerPause ends the buyer's own pause once it has run out.
func (s *Store) ClearBuyerPause(ctx context.Context, now time.Time) error {
	return s.Queries.ClearBuyerPause(ctx, &now)
}

// EndBuyerBudgetPause ends a budget pause of the buyer, at start-up when the
// budget has room again.
func (s *Store) EndBuyerBudgetPause(ctx context.Context) error {
	return s.Queries.EndBuyerBudgetPause(ctx)
}

// NegotiationUsage is what the agent spent on a negotiation: its paid calls,
// its steps, its failures in a row and the cost.
type NegotiationUsage struct {
	Calls, Steps, Errors int
	CostMicroUSD         int64
}

// UsageOutcome says what a call did for the counters: a step that was applied
// (resets the failures in a row), a failure, or neither.
type UsageOutcome int

const (
	UsageOther UsageOutcome = iota
	UsageStep
	UsageFailed
	// UsageReset clears the failures in a row without a step: the user was
	// asked after too many, and the agent tries again after the answer.
	UsageReset
)

// AddNegotiationUsage adds what calls cost to the negotiation, without a
// claim: a paid call counts also when the claim was lost meanwhile, so the caps
// never undercount. It returns the new totals.
func (s *Store) AddNegotiationUsage(ctx context.Context, id string, cost ai.Cost, outcome UsageOutcome) (NegotiationUsage, error) {
	if cost.Calls < 0 || cost.MicroUSD < 0 || cost.Calls > 1000 {
		return NegotiationUsage{}, errors.New("invalid AI cost")
	}
	row, err := s.Queries.AddNegotiationUsage(ctx, db.AddNegotiationUsageParams{
		ID: id, Calls: int32(cost.Calls), CostMicroUsd: cost.MicroUSD,
		Step: outcome == UsageStep, Failed: outcome == UsageFailed, Reset: outcome == UsageReset,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return NegotiationUsage{}, ErrNegotiationNotFound
	}
	if err != nil {
		return NegotiationUsage{}, err
	}
	return NegotiationUsage{Calls: int(row.AICalls), Steps: int(row.AISteps), Errors: int(row.AIErrors), CostMicroUSD: row.AICostMicroUsd}, nil
}

// NegotiationAIUsage reads the totals AddNegotiationUsage keeps.
func (s *Store) NegotiationAIUsage(ctx context.Context, id string) (NegotiationUsage, error) {
	row, err := s.Queries.NegotiationAIUsage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return NegotiationUsage{}, ErrNegotiationNotFound
	}
	if err != nil {
		return NegotiationUsage{}, err
	}
	return NegotiationUsage{Calls: int(row.AICalls), Steps: int(row.AISteps), Errors: int(row.AIErrors), CostMicroUSD: row.AICostMicroUsd}, nil
}
