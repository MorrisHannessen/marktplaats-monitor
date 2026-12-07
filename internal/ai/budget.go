package ai

import (
	"context"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// ErrBudget means the call doesn't fit in what's left of today's budget.
var ErrBudget = i18n.E("ai.budget_used")

// UsageStore keeps what each purpose spent per day, shared by every process;
// *store.Store is the real one.
type UsageStore interface {
	// ReserveAI adds amount to the purpose's reservations on day, and reports
	// false, changing nothing, when cost and reservations would pass budget.
	ReserveAI(ctx context.Context, purpose string, day time.Time, amount, budget int64) (bool, error)
	// SettleAI ends a reservation: it takes s.Reserved off the reservations and
	// adds the rest of s to the day.
	SettleAI(ctx context.Context, s Settlement) error
	// AIUsage is what the purpose spent and reserved on the days from first to
	// last, together.
	AIUsage(ctx context.Context, purpose string, first, last time.Time) (Usage, error)
}

// Usage is spend over one or more days. Money is in millionths of a dollar.
type Usage struct {
	Calls                     int64
	InputTokens, OutputTokens int64
	Cost, Reserved            int64
}

// Settlement ends a reservation on its own day, also after midnight.
type Settlement struct {
	Purpose                   string
	Day                       time.Time
	Reserved                  int64 // what the reservation held
	Cost                      int64 // what the call cost; 0 when OpenAI billed nothing
	Calls                     int64
	InputTokens, OutputTokens int64
}

// Budget is one purpose's daily budget. Every call reserves what it can cost
// at most before it goes out, so scrapers that call at the same time can't pass
// the budget together, and settles the real cost afterwards.
type Budget struct {
	Purpose string
	Daily   int64 // millionths of a dollar
	Store   UsageStore
	Now     func() time.Time
}

// Reservation is money set aside for one call, on the day it was made.
type Reservation struct {
	Purpose string
	Day     time.Time
	Amount  int64
}

func (b *Budget) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// BudgetError is a reservation that didn't fit in the budget of its day. It is
// an ErrBudget.
type BudgetError struct {
	Day    time.Time // the budget day that was full
	Amount int64     // what didn't fit
}

func (e *BudgetError) Error() string { return ErrBudget.Error() }
func (e *BudgetError) Unwrap() error { return ErrBudget }

// Reserve sets amount aside today, or returns a *BudgetError.
func (b *Budget) Reserve(ctx context.Context, amount int64) (Reservation, error) {
	r := Reservation{Purpose: b.Purpose, Day: Day(b.now()), Amount: amount}
	if amount > b.Daily {
		return r, &BudgetError{Day: r.Day, Amount: amount}
	}
	ok, err := b.Store.ReserveAI(ctx, r.Purpose, r.Day, amount, b.Daily)
	if err != nil {
		return r, err
	}
	if !ok {
		return r, &BudgetError{Day: r.Day, Amount: amount}
	}
	return r, nil
}

// settleTimeout bounds a settle: it runs even when the call's context is done,
// so a shutdown leaves nothing reserved, but never waits on Postgres forever.
const settleTimeout = 10 * time.Second

func (b *Budget) settle(ctx context.Context, s Settlement) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	return b.Store.SettleAI(ctx, s)
}

// Settle ends r with what the call used.
func (b *Budget) Settle(ctx context.Context, r Reservation, price Price, used Tokens) error {
	return b.settle(ctx, Settlement{Purpose: r.Purpose, Day: r.Day, Reserved: r.Amount,
		Cost: price.MicroUSD(used.Input, used.Output), Calls: 1, InputTokens: used.Input, OutputTokens: used.Output})
}

// SettleCost ends r with what a call and its retries came to, as the client
// counted it.
func (b *Budget) SettleCost(ctx context.Context, r Reservation, c Cost) error {
	return b.settle(ctx, Settlement{Purpose: r.Purpose, Day: r.Day, Reserved: r.Amount,
		Cost: c.MicroUSD, Calls: c.Calls, InputTokens: c.InputTokens, OutputTokens: c.OutputTokens})
}

// Charge ends r as spent in full: OpenAI may have billed a call whose answer
// never arrived.
func (b *Budget) Charge(ctx context.Context, r Reservation) error {
	return b.settle(ctx, Settlement{Purpose: r.Purpose, Day: r.Day, Reserved: r.Amount, Cost: r.Amount, Calls: 1})
}

// Release ends r without cost, for a call OpenAI refused before doing anything.
func (b *Budget) Release(ctx context.Context, r Reservation) error {
	return b.settle(ctx, Settlement{Purpose: r.Purpose, Day: r.Day, Reserved: r.Amount})
}

// Room reports whether amount still fits in today's budget.
func (b *Budget) Room(ctx context.Context, amount int64) (bool, error) {
	day := Day(b.now())
	used, err := b.Store.AIUsage(ctx, b.Purpose, day, day)
	if err != nil {
		return false, err
	}
	return used.Cost+used.Reserved+amount <= b.Daily, nil
}

// Today is what was spent and reserved today.
func (b *Budget) Today(ctx context.Context) (Usage, error) {
	return b.On(ctx, Day(b.now()))
}

// On is what was spent and reserved on one budget day.
func (b *Budget) On(ctx context.Context, day time.Time) (Usage, error) {
	return b.Store.AIUsage(ctx, b.Purpose, day, day)
}

// Month is what was spent this month, today included.
func (b *Budget) Month(ctx context.Context) (Usage, error) {
	now := b.now()
	return b.Store.AIUsage(ctx, b.Purpose, MonthStart(now), Day(now))
}
