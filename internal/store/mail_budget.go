package store

import (
	"context"
	"sync/atomic"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// MailBudget is how many emails the app queues in total, an hour and a day
// (#106): every other limit is per address or per IP, and the providers'
// quotas are small (docs/OPERATIONS.md). The zero value is no budget.
type MailBudget struct {
	Hour, Day int
}

// Off is whether there is no budget.
func (b MailBudget) Off() bool { return b.Hour == 0 && b.Day == 0 }

// MinMailBudget is the smallest budget an hour or a day can be: below it a
// group's share rounds down to no email at all.
const MinMailBudget = 2

// MailGroup is who an email is for, and with it how much of the budget it
// may use.
type MailGroup int

const (
	// MailPublic is what anyone can have sent to any address: a sign-up or
	// sign-in code, "you already have an account", and the contact form. It
	// stops at three quarters, so a quarter stays for the accounts' own.
	MailPublic MailGroup = iota
	// MailAccount is a link for an account that exists: a password reset or
	// an email change. It may use the whole budget.
	MailAccount
	// MailAlerts is the deal emails. They stop at half, so they can't crowd
	// out sign-ups; Telegram is unaffected.
	MailAlerts
	// MailNotices tell an account what happened, with an undo link. They may
	// go a tenth past the budget, still below the provider's quota at the
	// defaults (90 a day, Resend's 100), and at most NoticesPerDay of a kind
	// to one account: past either, the notice is skipped, not the action.
	MailNotices
)

// NoticesPerDay is how many notices of one kind an account gets in a day:
// changing a password back and forth can't burn the provider's quota.
const NoticesPerDay = 5

// mailShare is the percentage of the budget a group may use.
var mailShare = map[MailGroup]int{MailPublic: 75, MailAccount: 100, MailAlerts: 50, MailNotices: 110}

// MaxMailBudget is the largest budget an hour or a day can be.
const MaxMailBudget = 100_000

// ErrMailBudget refuses an email the budget has no room for: 429, try again
// in an hour.
var ErrMailBudget = i18n.E("mail.budget")

// MailGroupOf is the group of an email of kind. A kind not listed is public,
// the smallest share, until it is given its own.
func MailGroupOf(kind mail.Kind) MailGroup {
	switch kind {
	case mail.KindPasswordReset, mail.KindEmailChange:
		return MailAccount
	case mail.KindAlert:
		return MailAlerts
	case mail.KindPasswordChanged, mail.KindEmailChanged, mail.KindAccountDeleted, mail.KindAccountRestored:
		return MailNotices
	default:
		return MailPublic
	}
}

// limits is what group may reach this hour and in the last 24 hours, rounded
// down.
func (b MailBudget) limits(group MailGroup) (hour, day int64) {
	share := int64(mailShare[group])
	return int64(b.Hour) * share / 100, int64(b.Day) * share / 100
}

func budgetHour(now time.Time) time.Time { return now.UTC().Truncate(time.Hour) }

func (b MailBudget) room(used db.MailBudgetUsedRow, group MailGroup) bool {
	if b.Off() {
		return true
	}
	hour, day := b.limits(group)
	return used.HourSent < hour && used.DaySent < day
}

// MailBudgetRoom is whether group may queue an email now. A route asks before
// it looks up anything, so the answer is the same for every address; without
// room it counts the refusal, for the admin's alert.
func (s *Store) MailBudgetRoom(ctx context.Context, group MailGroup, now time.Time) (bool, error) {
	if s.MailBudget.Off() {
		return true, nil
	}
	hour := budgetHour(now)
	used, err := s.Queries.MailBudgetUsed(ctx, db.MailBudgetUsedParams{Hour: hour, Since: hour.Add(-24 * time.Hour)})
	if err != nil {
		return false, err
	}
	if s.MailBudget.room(used, group) {
		return true, nil
	}
	s.noteRefusal(group)
	return false, s.flushMailRefusals(ctx, hour)
}

// mailRefusals are refusals not written yet. A take refused in a transaction
// can't write its own: the row would roll back with it, and a second
// connection while holding the budget's lock can wait for good on a pool the
// lock's other waiters fill. So it notes them here, and MailBudgetRoom and
// MailBudgetUsage write them, outside any transaction.
type mailRefusals struct{ refused, held atomic.Int64 }

// noteRefusal notes what the budget refused group: held-back alert emails
// apart, since those are routine while alerts are busy, and the alert is for
// people turned away.
func (s *Store) noteRefusal(group MailGroup) {
	if s.mailRefused == nil {
		return
	}
	if group == MailAlerts {
		s.mailRefused.held.Add(1)
	} else {
		s.mailRefused.refused.Add(1)
	}
}

// flushMailRefusals writes the noted refusals to hour. On the pool: call it
// outside any transaction.
func (s *Store) flushMailRefusals(ctx context.Context, hour time.Time) error {
	if s.mailRefused == nil {
		return nil
	}
	if n := s.mailRefused.refused.Swap(0); n > 0 {
		if err := s.Queries.AddMailBudgetRefused(ctx, db.AddMailBudgetRefusedParams{Hour: hour, N: int32(n)}); err != nil {
			s.mailRefused.refused.Add(n)
			return err
		}
	}
	if n := s.mailRefused.held.Swap(0); n > 0 {
		if err := s.Queries.AddMailAlertsHeld(ctx, db.AddMailAlertsHeldParams{Hour: hour, N: int32(n)}); err != nil {
			s.mailRefused.held.Add(n)
			return err
		}
	}
	return nil
}

// takeMailBudget counts an email of kind against the budget, in the
// transaction that queues it, or is ErrMailBudget without room, which rolls
// that transaction back.
func (s *Store) takeMailBudget(ctx context.Context, q *db.Queries, kind mail.Kind, now time.Time) error {
	return s.takeMailGroup(ctx, q, MailGroupOf(kind), now)
}

// countMailBudget takes a slot of group for a request that emails nobody: an
// unknown address, an admin's, or one that already got its email. The counter
// moves as it does for an address that gets one, so it can't tell them apart
// (#106).
func (s *Store) countMailBudget(ctx context.Context, q *db.Queries, group MailGroup, now time.Time) error {
	return s.takeMailGroup(ctx, q, group, now)
}

// takeMailGroup takes a slot of group, last in the caller's transaction.
// Takers queue on one lock for the whole budget until their transactions
// end, so the counts each reads are the counts it adds to.
func (s *Store) takeMailGroup(ctx context.Context, q *db.Queries, group MailGroup, now time.Time) error {
	if s.MailBudget.Off() {
		return nil
	}
	hour := budgetHour(now)
	if err := q.LockMailBudget(ctx); err != nil {
		return err
	}
	used, err := q.MailBudgetUsed(ctx, db.MailBudgetUsedParams{Hour: hour, Since: hour.Add(-24 * time.Hour)})
	if err != nil {
		return err
	}
	if !s.MailBudget.room(used, group) {
		s.noteRefusal(group)
		return ErrMailBudget
	}
	if err := q.AddMailBudgetSent(ctx, hour); err != nil {
		return err
	}
	return q.DeleteOldMailBudget(ctx, hour.Add(-48*time.Hour))
}

// MailBudgetUse is the budget and what it counted, for the metrics.
type MailBudgetUse struct {
	Budget                                       MailBudget
	HourSent, DaySent, DayRefused, DayAlertsHeld int64
}

// MailBudgetUsage is the budget's use now.
func (s *Store) MailBudgetUsage(ctx context.Context, now time.Time) (MailBudgetUse, error) {
	hour := budgetHour(now)
	if err := s.flushMailRefusals(ctx, hour); err != nil {
		return MailBudgetUse{}, err
	}
	used, err := s.Queries.MailBudgetUsed(ctx, db.MailBudgetUsedParams{Hour: hour, Since: hour.Add(-24 * time.Hour)})
	return MailBudgetUse{Budget: s.MailBudget, HourSent: used.HourSent, DaySent: used.DaySent, DayRefused: used.DayRefused, DayAlertsHeld: used.DayAlertsHeld}, err
}
