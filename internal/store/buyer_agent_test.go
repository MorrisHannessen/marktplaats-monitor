package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/buyer"
)

// The buyer's pause and the scam check's are apart: each one's budget and
// plain failures stop only itself; the key and OpenAI's limit stop both.
func TestBuyerPauseApart(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Microsecond)
	later := now.Add(time.Hour)

	// The scam check's budget pause doesn't stop the buyer.
	if err := s.PauseAI(ctx, now, later, ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	if until, _, _, err := s.BuyerPause(ctx); err != nil || !until.IsZero() {
		t.Fatalf("a scam budget pause stops the buyer: %v %v", until, err)
	}
	// The buyer's budget pause doesn't touch the scam check's.
	if err := s.PauseBuyer(ctx, now, later.Add(time.Hour), &ai.BudgetError{Day: now, Amount: 1}); err != nil {
		t.Fatal(err)
	}
	until, reason, _, err := s.BuyerPause(ctx)
	if err != nil || !until.Equal(later.Add(time.Hour)) || reason != "budget" {
		t.Fatalf("buyer pause: %v %q %v", until, reason, err)
	}
	if scamUntil, scamReason, _, _ := s.AIPauseInfo(ctx); !scamUntil.Equal(later) || scamReason != "budget" {
		t.Fatalf("the buyer changed the scam pause: %v %q", scamUntil, scamReason)
	}
	// A plain failure doesn't replace the buyer's budget pause.
	if err := s.PauseBuyer(ctx, now, later.Add(3*time.Hour), errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if _, reason, _, _ := s.BuyerPause(ctx); reason != "budget" {
		t.Fatalf("a plain failure replaced the budget pause: %q", reason)
	}

	// A refused key pauses the shared pause, so both stop.
	if err := s.EndBuyerBudgetPause(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.EndBudgetPause(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseBuyer(ctx, now, later, ai.ErrBadKey); err != nil {
		t.Fatal(err)
	}
	if _, reason, _, _ := s.AIPauseInfo(ctx); reason != "bad_key" {
		t.Fatalf("a bad key doesn't pause the scam check: %q", reason)
	}
	if until, reason, _, _ := s.BuyerPause(ctx); reason != "bad_key" || !until.Equal(later) {
		t.Fatalf("a bad key doesn't pause the buyer: %v %q", until, reason)
	}
	// A plain failure of the scam check doesn't stop the buyer.
	if err := s.ResumeAI(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseAI(ctx, now, later, errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if until, _, _, _ := s.BuyerPause(ctx); !until.IsZero() {
		t.Fatalf("a scam failure stops the buyer: %v", until)
	}
}

func TestAddNegotiationUsage(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)

	u, err := s.AddNegotiationUsage(ctx, id, ai.Cost{Calls: 1, MicroUSD: 300}, UsageFailed)
	if err != nil || u != (NegotiationUsage{Calls: 1, Errors: 1, CostMicroUSD: 300}) {
		t.Fatalf("after a failure: %+v %v", u, err)
	}
	// A retried call counts twice, and a good step resets the failures.
	u, _ = s.AddNegotiationUsage(ctx, id, ai.Cost{Calls: 2, MicroUSD: 700}, UsageStep)
	if u != (NegotiationUsage{Calls: 3, Steps: 1, CostMicroUSD: 1000}) {
		t.Fatalf("after a step: %+v", u)
	}
	// Counted without a claim: no claim was ever taken here.
	if got, _ := s.NegotiationAIUsage(ctx, id); got != u {
		t.Fatalf("read back %+v, want %+v", got, u)
	}
	// The unclear question after too many failures starts the count again.
	u, _ = s.AddNegotiationUsage(ctx, id, ai.Cost{Calls: 1, MicroUSD: 10}, UsageFailed)
	if u.Errors != 1 {
		t.Fatalf("errors %d, want 1", u.Errors)
	}
	u, _ = s.AddNegotiationUsage(ctx, id, ai.Cost{}, UsageReset)
	if u.Errors != 0 || u.Steps != 1 || u.Calls != 4 {
		t.Fatalf("after a reset: %+v", u)
	}
	if _, err := s.AddNegotiationUsage(ctx, id, ai.Cost{Calls: -1}, UsageOther); err == nil {
		t.Fatal("a negative cost is added")
	}
	if _, err := s.AddNegotiationUsage(ctx, "019a0000-0000-7000-8000-000000000000", ai.Cost{Calls: 1}, UsageOther); !errors.Is(err, ErrNegotiationNotFound) {
		t.Fatalf("an unknown negotiation: %v", err)
	}
}

func TestMetricsBuyerEvents(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	add := func(kind, actor string, at time.Time) {
		t.Helper()
		if _, err := s.DB.Exec(ctx, `INSERT INTO negotiation_events (negotiation_id, seq, kind, actor, at)
			SELECT $1, coalesce(max(seq), 0) + 1, $2, $3, $4 FROM negotiation_events WHERE negotiation_id = $1`, id, kind, actor, at); err != nil {
			t.Fatal(err)
		}
	}
	add("message_out", "ai", now.Add(-time.Hour))
	add("message_out", "ai", now.Add(-2*time.Hour))
	add("bid_out", "ai", now.Add(-25*time.Hour))
	add("message_out", "user", now.Add(-time.Hour))
	m, err := s.Metrics(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if m.BuyerEventsDay["message_out"] != 2 || m.BuyerEventsDay["bid_out"] != 0 {
		t.Fatalf("buyer events %v", m.BuyerEventsDay)
	}
}

func TestUnclearQuestionResetsErrors(t *testing.T) {
	// The count starts again only when the unclear question is stored.
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	for range 3 {
		if _, err := s.AddNegotiationUsage(ctx, id, ai.Cost{Calls: 1}, UsageFailed); err != nil {
			t.Fatal(err)
		}
	}
	dueOnly(t, s, id, now)
	c := mustClaim(t, s, "agent", now)
	if _, err := s.Ask(ctx, c.ID, c.ClaimID, buyer.Question{Kind: buyer.AboutUnclear, Note: "?", ExpiresAt: now.Add(time.Hour),
		Step: buyer.Step{SeenSeq: c.EventSeq}}, now); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.NegotiationAIUsage(ctx, id); u.Errors != 0 || u.Calls != 3 {
		t.Fatalf("after the question: %+v", u)
	}
}

func TestKeyPauseReplacesScamBudgetPause(t *testing.T) {
	// The scam check's budget pause until midnight doesn't hide a refused key
	// from the buyer: the key pause replaces it, also with the same end.
	s := testStore(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Microsecond)
	midnight := ai.NextMidnight(now)
	if err := s.PauseAI(ctx, now, midnight, ai.ErrBudget); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseBuyer(ctx, now, midnight, ai.ErrBadKey); err != nil {
		t.Fatal(err)
	}
	if until, reason, _, err := s.BuyerPause(ctx); err != nil || reason != "bad_key" || !until.Equal(midnight) {
		t.Fatalf("buyer pause: %v %q %v", until, reason, err)
	}
}
