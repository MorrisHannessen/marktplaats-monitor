package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The AI buyer's switches, stops and caps (#83). The buyer acts for an
// account only while it is on (the buyer_on view): an admin, until the art.
// 50 decision opens it, switched on by an admin, not stopped by the user, and
// the buyer not stopped for everyone. A start, a step that queues, a yes and
// a stop take the account's switch row FOR UPDATE, after the user's row and
// before any negotiation, so the caps and the stops are checked one at a time
// per account. Every stop pauses the open negotiations with its reason,
// closes their questions and cancels what was queued; a resume un-pauses
// only what nothing else still holds. See docs/BUYER.md.

var (
	// ErrBuyerStopped: the buyer is stopped for the account, its product or
	// everyone; resume first.
	ErrBuyerStopped = i18n.E("buyer.stopped")
	// ErrBuyerOpenCap: the account has as many open negotiations as it may.
	ErrBuyerOpenCap = i18n.E("buyer.open_cap")
	// ErrBuyerSpendCap: a bid or price the AI wants would pass the account's
	// spend cap; it asks the user instead.
	ErrBuyerSpendCap = i18n.E("buyer.spend_cap_hit")
	// ErrActionStopped: a claimed action may no longer go out (a stop, a
	// pause, the account switched off); nothing of it went out.
	ErrActionStopped = errors.New("the action may no longer go out")
	// ErrActionOverCap: a claimed AI bid no longer fits the spend cap.
	ErrActionOverCap = errors.New("the bid no longer fits the spend cap")
)

// Why a negotiation is paused (negotiations.pause_reason).
const (
	PauseByUser    = "user"
	PauseByStop    = "stop"
	PauseByProduct = "product"
	PauseForAll    = "all"
	PauseByOff     = "off"
)

// Where a stop came from (buyer_switches.stopped_via).
const (
	ViaDashboard = "dashboard"
	ViaTelegram  = "telegram"
	ViaMCP       = "mcp"
)

// What a negotiation's step was allowed by, in the log (#83).
const (
	RuleAuto = "auto"
	RuleYes  = "yes"
	RuleUser = "user"
)

// BuyerLimits are the caps per account, checked in code on every action.
// Zero takes the default.
type BuyerLimits struct {
	// Messages and Bids an account sends in 24 hours (on top of #75's cap of
	// all actions); Open negotiations at once.
	Messages, Bids, Open int
	// HeldFor is how long an action may wait to go out (a cap, a stopped
	// session, a rate limit) before it no longer fits the thread and fails.
	HeldFor time.Duration
	// Disclosure is #71's art. 50 line: "first" puts it in the AI's first
	// message of a negotiation, "off" (the default) nowhere.
	Disclosure string
}

// The default caps (#83).
const (
	DefaultMessagesADay = 40
	DefaultBidsADay     = 20
	DefaultOpen         = 10
	DefaultHeldFor      = 6 * time.Hour
	DisclosureFirst     = "first"
	DisclosureOff       = "off"
)

func (s *Store) limits() BuyerLimits {
	l := s.BuyerLimits
	if l.Messages <= 0 {
		l.Messages = DefaultMessagesADay
	}
	if l.Bids <= 0 {
		l.Bids = DefaultBidsADay
	}
	if l.Open <= 0 {
		l.Open = DefaultOpen
	}
	if l.HeldFor <= 0 {
		l.HeldFor = DefaultHeldFor
	}
	// Off unless set (#71 Q19 C): the owner is the only user for now.
	if l.Disclosure != DisclosureFirst {
		l.Disclosure = DisclosureOff
	}
	return l
}

// buyerAllowed checks, holding the account's row against a delete, a block
// or a role change, and its switch row against a stop, that the buyer is on
// for it now: what lets the AI or the user go on (a start, a step, a yes, a
// resume, a take-over). A pause never needs it.
func buyerAllowed(ctx context.Context, q *db.Queries, account string) error {
	allowed, err := q.BuyerAccountAllowed(ctx, account)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed {
		return ErrBuyerOff
	}
	if err != nil {
		return err
	}
	sw, err := q.LockBuyerSwitch(ctx, account)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && sw.EnabledAt == nil {
		return ErrBuyerOff
	}
	if err != nil {
		return err
	}
	if sw.StoppedAt != nil {
		return ErrBuyerStopped
	}
	all, err := q.BuyerStoppedForAll(ctx)
	if err != nil {
		return err
	}
	if all != nil {
		return ErrBuyerStopped
	}
	return nil
}

// lockSwitch makes the account's switch row if it has none and holds it.
func lockSwitch(ctx context.Context, q *db.Queries, account string, now time.Time) (db.LockBuyerSwitchRow, error) {
	if err := q.EnsureBuyerSwitch(ctx, db.EnsureBuyerSwitchParams{UserID: account, Now: now}); err != nil {
		return db.LockBuyerSwitchRow{}, err
	}
	return q.LockBuyerSwitch(ctx, account)
}

// notice queues a Telegram notice for account, sent by the buyer's round.
func notice(ctx context.Context, q *db.Queries, account, kind string, data map[string]any, now time.Time) error {
	if data == nil {
		data = map[string]any{}
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return q.InsertBuyerNotice(ctx, db.InsertBuyerNoticeParams{UserID: account, Kind: kind, Data: b, Now: now})
}

// capHit records that a cap was hit: a notice once a day per cap.
func capHit(ctx context.Context, q *db.Queries, account, cap string, now time.Time) error {
	_, err := q.InsertCapNotice(ctx, db.InsertCapNoticeParams{UserID: account, Cap: cap, Now: now, Since: now.Add(-24 * time.Hour)})
	return err
}

// pauseFor pauses n for reason, like pause: its question closes and what was
// queued is cancelled, the user's own too, as a stop sends nothing. One that
// is paused already keeps its reason, but a stop still cancels what the user
// queued there: nothing old goes out after a resume.
func pauseFor(ctx context.Context, q *db.Queries, n *db.Negotiation, reason string, now time.Time) (bool, error) {
	if buyer.State(n.State).Final() {
		return false, nil
	}
	if n.PausedAt != nil {
		if reason != PauseByUser {
			_, err := q.CancelPendingActions(ctx, db.CancelPendingActionsParams{NegotiationID: n.ID, Now: now})
			return false, err
		}
		return false, nil
	}
	if err := closeQuestion(ctx, q, n, "cancelled", byUser, true, now); err != nil {
		return false, err
	}
	if _, err := q.CancelPendingActions(ctx, db.CancelPendingActionsParams{NegotiationID: n.ID, AIOnly: reason == PauseByUser, Now: now}); err != nil {
		return false, err
	}
	if err := q.SetNegotiationPause(ctx, db.SetNegotiationPauseParams{ID: n.ID, PausedAt: &now, PauseReason: &reason, Now: now}); err != nil {
		return false, err
	}
	n.PausedAt, n.PauseReason = &now, &reason
	data, err := json.Marshal(map[string]string{"why": reason})
	if err != nil {
		return false, err
	}
	actor := byUser
	if reason == PauseForAll || reason == PauseByOff {
		actor = byApp
	}
	return true, addEvent(ctx, q, n.ID, event{kind: eventPaused, actor: actor, data: data}, now)
}

// pauseAll pauses the open negotiations ids for reason.
func pauseAll(ctx context.Context, q *db.Queries, ids []string, reason string, now time.Time) (int, error) {
	paused := 0
	for _, id := range ids {
		n, err := q.LockNegotiation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return paused, err
		}
		did, err := pauseFor(ctx, q, &n, reason, now)
		if err != nil {
			return paused, err
		}
		if did {
			paused++
		}
	}
	return paused, nil
}

// heldBy is what still holds n back: the stop for everyone, the account
// switched off or stopped, or its product paused; "" for nothing. The caller
// holds n, so it reads without locks: the stops lock app_state, the switch or
// the watch before the negotiations, and a stop that commits meanwhile locks
// n after this and pauses it again.
func heldBy(ctx context.Context, q *db.Queries, n db.Negotiation) (string, error) {
	all, err := q.BuyerStoppedForAllNow(ctx)
	if err != nil {
		return "", err
	}
	if all != nil {
		return PauseForAll, nil
	}
	sw, err := q.BuyerSwitch(ctx, n.UserID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return PauseByOff, nil
	case err != nil:
		return "", err
	case sw.EnabledAt == nil:
		return PauseByOff, nil
	case sw.StoppedAt != nil:
		return PauseByStop, nil
	}
	w, err := q.WatchBuyerPauseNow(ctx, n.WatchID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if w != nil {
		return PauseByProduct, nil
	}
	return "", nil
}

// resumeHeld un-pauses the negotiations ids that a stop, a product's pause,
// the stop for everyone or the switch paused, when nothing holds them any
// more; one still held takes the reason that holds it. A negotiation the
// user paused by hand stays paused. The agent wakes and reads the thread
// again: nothing queued before went out.
func resumeHeld(ctx context.Context, q *db.Queries, ids []string, actor string, now time.Time) (int, error) {
	resumed := 0
	for _, id := range ids {
		n, err := q.LockNegotiation(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return resumed, err
		}
		if n.PausedAt == nil || n.FinishedAt != nil || n.PauseReason == nil || *n.PauseReason == PauseByUser {
			continue
		}
		held, err := heldBy(ctx, q, n)
		if err != nil {
			return resumed, err
		}
		if held != "" {
			if held != *n.PauseReason {
				if err := q.SetNegotiationPause(ctx, db.SetNegotiationPauseParams{ID: n.ID, PausedAt: n.PausedAt, PauseReason: &held, Now: now}); err != nil {
					return resumed, err
				}
			}
			continue
		}
		// What a sender handed back while the pause was being written found
		// it not yet paused and went back to pending: it was queued before
		// the pause, so it never goes out after (#83).
		if _, err := q.CancelPendingActions(ctx, db.CancelPendingActionsParams{NegotiationID: n.ID, Now: now}); err != nil {
			return resumed, err
		}
		if err := q.SetNegotiationPause(ctx, db.SetNegotiationPauseParams{ID: n.ID, Now: now}); err != nil {
			return resumed, err
		}
		data, err := json.Marshal(map[string]string{"why": *n.PauseReason})
		if err != nil {
			return resumed, err
		}
		if err := addEvent(ctx, q, n.ID, event{kind: eventResumed, actor: actor, data: data}, now); err != nil {
			return resumed, err
		}
		if err := wake(ctx, q, n.ID, now, now); err != nil {
			return resumed, err
		}
		resumed++
	}
	return resumed, nil
}

// StopBuyer stops the AI buyer for an account, from via (/stop in Telegram,
// the dashboard, MCP): the stop is written first, under the switch row, so a
// start after it sees it, then every open negotiation is paused, their
// questions close and what was queued is cancelled, the user's own included.
// Nothing new starts until ResumeBuyer. It returns how many it paused, and
// confirms update (0: none) in the same transaction. Stopping works whether
// or not the account may use the buyer.
func (s *Store) StopBuyer(ctx context.Context, account, via string, update int64, now time.Time) (int, error) {
	if !uuidPattern.MatchString(account) {
		return 0, ErrNegotiationNotFound
	}
	paused := 0
	err := s.InTx(ctx, func(q *db.Queries) error {
		paused = 0
		// The account's row first, then its switch, then the negotiations in
		// the order of their IDs, as an account delete takes them.
		if _, err := q.BuyerAccountAllowed(ctx, account); errors.Is(err, pgx.ErrNoRows) {
			return ErrNegotiationNotFound
		} else if err != nil {
			return err
		}
		sw, err := lockSwitch(ctx, q, account, now)
		if err != nil {
			return err
		}
		if sw.StoppedAt == nil {
			if err := q.SetBuyerStopped(ctx, db.SetBuyerStoppedParams{UserID: account, StoppedAt: &now, StoppedVia: via, Now: now}); err != nil {
				return err
			}
			if via != ViaTelegram {
				if err := notice(ctx, q, account, "stopped", map[string]any{"via": via}, now); err != nil {
					return err
				}
			}
		}
		ids, err := q.OpenNegotiationsOfUser(ctx, account)
		if err != nil {
			return err
		}
		if paused, err = pauseAll(ctx, q, ids, PauseByStop, now); err != nil {
			return err
		}
		return confirmUpdate(ctx, q, update, now)
	})
	return paused, err
}

// ResumeBuyer lifts the account's stop and un-pauses what the stop paused,
// unless something else still holds it. A key never resumes (MCP): only the
// dashboard and the linked Telegram chat call this. From Telegram, chat (0:
// not Telegram) must still be linked to account, checked in the transaction:
// ErrApprovalNotFound when it isn't. It returns how many negotiations go on,
// and confirms update in the same transaction.
func (s *Store) ResumeBuyer(ctx context.Context, account, via string, chat, update int64, now time.Time) (int, error) {
	if !uuidPattern.MatchString(account) {
		return 0, ErrNegotiationNotFound
	}
	resumed := 0
	err := s.InTx(ctx, func(q *db.Queries) error {
		resumed = 0
		allowed, err := q.BuyerAccountAllowed(ctx, account)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !allowed {
			return ErrBuyerOff
		}
		if err != nil {
			return err
		}
		sw, err := lockSwitch(ctx, q, account, now)
		if err != nil {
			return err
		}
		// The account, its switch, then the chat, as an answer takes them.
		if err := lockBuyerChat(ctx, q, chat, account); err != nil {
			return err
		}
		if sw.StoppedAt != nil {
			if err := q.SetBuyerStopped(ctx, db.SetBuyerStoppedParams{UserID: account, Now: now}); err != nil {
				return err
			}
			// A stop or resume from Telegram is answered there already.
			if via != ViaTelegram {
				if err := notice(ctx, q, account, "resumed", map[string]any{"via": via}, now); err != nil {
					return err
				}
			}
		}
		ids, err := q.PausedNegotiationsOf(ctx, account)
		if err != nil {
			return err
		}
		if resumed, err = resumeHeld(ctx, q, ids, byUser, now); err != nil {
			return err
		}
		return confirmUpdate(ctx, q, update, now)
	})
	return resumed, err
}

// BuyerStatus is where the buyer stands for an account, and what its caps
// leave today.
type BuyerStatus struct {
	// Allowed: the account may have the buyer (an admin, until art. 50 is
	// decided). Enabled: an admin switched it on. Stopped: the user stopped
	// it. StoppedForAll: an admin stopped it for everyone. On: it acts.
	Allowed       bool    `json:"allowed"`
	Enabled       bool    `json:"enabled"`
	Stopped       bool    `json:"stopped"`
	StoppedVia    string  `json:"stopped_via,omitempty"`
	StoppedForAll bool    `json:"stopped_for_all"`
	On            bool    `json:"on"`
	Caps          CapsUse `json:"caps"`
}

// CapsUse is what an account used of its caps, and the caps.
type CapsUse struct {
	Messages     int64  `json:"messages"`
	MessagesCap  int    `json:"messages_cap"`
	Bids         int64  `json:"bids"`
	BidsCap      int    `json:"bids_cap"`
	Open         int64  `json:"open"`
	OpenCap      int    `json:"open_cap"`
	SpentDay     int64  `json:"spent_day_cents"`
	SpendCapDay  *int64 `json:"spend_cap_day_cents"`
	SpentWeek    int64  `json:"spent_week_cents"`
	SpendCapWeek *int64 `json:"spend_cap_week_cents"`
}

// BuyerStatus returns where the buyer stands for account.
func (s *Store) BuyerStatus(ctx context.Context, account string, now time.Time) (BuyerStatus, error) {
	var out BuyerStatus
	if !uuidPattern.MatchString(account) {
		return out, ErrBuyerOff
	}
	allowed, err := s.Queries.BuyerAccountAllowed(ctx, account)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.Allowed = allowed
	sw, err := s.Queries.BuyerSwitch(ctx, account)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out.Enabled, out.Stopped, out.StoppedVia = sw.EnabledAt != nil, sw.StoppedAt != nil, sw.StoppedVia
	all, err := s.Queries.BuyerStoppedForAll(ctx)
	if err != nil {
		return out, err
	}
	out.StoppedForAll = all != nil
	if out.On, err = s.Queries.BuyerOn(ctx, account); err != nil {
		return out, err
	}
	out.Caps, err = capsUse(ctx, s.Queries, s.limits(), account, now)
	return out, err
}

func capsUse(ctx context.Context, q *db.Queries, l BuyerLimits, account string, now time.Time) (CapsUse, error) {
	out := CapsUse{MessagesCap: l.Messages, BidsCap: l.Bids, OpenCap: l.Open}
	sent, err := q.CountSentToday(ctx, db.CountSentTodayParams{UserID: account, Since: now.Add(-24 * time.Hour)})
	if err != nil {
		return out, err
	}
	out.Messages, out.Bids = sent.Messages, sent.Bids
	if out.Open, err = q.CountOpenNegotiations(ctx, account); err != nil {
		return out, err
	}
	settings, err := spendCaps(ctx, q, account)
	if err != nil {
		return out, err
	}
	out.SpendCapDay, out.SpendCapWeek = settings.SpendCapDayCents, settings.SpendCapWeekCents
	if out.SpentDay, err = committed(ctx, q, account, now.Add(-24*time.Hour), ""); err != nil {
		return out, err
	}
	out.SpentWeek, err = committed(ctx, q, account, now.Add(-7*24*time.Hour), "")
	return out, err
}

// committed is the money the account's negotiations other than except
// committed since since. What counts as money is #93's open Q1: every bid
// that was sent or is being sent, taken back or not, and every price agreed
// (the CommittedCents query); this is the one place that reads it.
func committed(ctx context.Context, q *db.Queries, account string, since time.Time, except string) (int64, error) {
	rows, err := q.CommittedCents(ctx, db.CommittedCentsParams{UserID: account, Since: since})
	if err != nil {
		return 0, err
	}
	var sum int64
	for _, r := range rows {
		if r.ID != except {
			sum += r.Cents
		}
	}
	return sum, nil
}

// spendRoom is the most negotiation may commit in all (its own earlier bids
// included) without passing the account's spend caps: nil without a cap.
func spendRoom(ctx context.Context, q *db.Queries, account, negotiation string, now time.Time) (*int64, error) {
	settings, err := spendCaps(ctx, q, account)
	if err != nil {
		return nil, err
	}
	var room *int64
	for _, c := range []struct {
		cap    *int64
		window time.Duration
	}{{settings.SpendCapDayCents, 24 * time.Hour}, {settings.SpendCapWeekCents, 7 * 24 * time.Hour}} {
		if c.cap == nil {
			continue
		}
		others, err := committed(ctx, q, account, now.Add(-c.window), negotiation)
		if err != nil {
			return nil, err
		}
		left := max(*c.cap-others, 0)
		if room == nil || left < *room {
			room = &left
		}
	}
	return room, nil
}

// spends is the money a step commits: its highest bid, or the price it
// agrees; 0 for none.
func spends(step buyer.Step) int64 {
	var most int64
	for _, send := range step.Send {
		if send.Kind == buyer.SendBid {
			most = max(most, send.AmountCents)
		}
	}
	if step.To == buyer.Agreed {
		most = max(most, step.AgreedCents)
	}
	return most
}

// checkSpend refuses an AI step that would pass the account's spend caps
// with ErrBuyerSpendCap.
func checkSpend(ctx context.Context, q *db.Queries, n *db.Negotiation, step buyer.Step, now time.Time) error {
	amount := spends(step)
	if amount == 0 {
		return nil
	}
	room, err := spendRoom(ctx, q, n.UserID, n.ID, now)
	if err != nil || room == nil || amount <= *room {
		return err
	}
	// The caller records the hit, after this transaction rolls back.
	return ErrBuyerSpendCap
}

// fromYes reports whether an action was queued by the user's answer to a
// question (a yes's step, or their own words): a yes may go over the caps on
// money, as the Koopregels say what the AI may do without one.
func fromYes(sendKey string) bool { return strings.HasPrefix(sendKey, approvalKey) }

// Caps is what an account may still do today, for the agent (#83's
// agent.Situation.CapsLeft): the guards check the money against SpendRoom.
type Caps struct {
	Messages, Bids int
	// SpendRoom is the most this negotiation may commit in all; nil: no cap.
	SpendRoom *int64
}

// BuyerCaps returns what account may still do today in negotiation.
func (s *Store) BuyerCaps(ctx context.Context, account, negotiation string, now time.Time) (Caps, error) {
	l := s.limits()
	sent, err := s.Queries.CountSentToday(ctx, db.CountSentTodayParams{UserID: account, Since: now.Add(-24 * time.Hour)})
	if err != nil {
		return Caps{}, err
	}
	room, err := spendRoom(ctx, s.Queries, account, negotiation, now)
	caps := Caps{Messages: max(l.Messages-int(sent.Messages), 0), Bids: max(l.Bids-int(sent.Bids), 0), SpendRoom: room}
	// A cap used up is noted once a day: what is over it waits for room.
	if caps.Messages == 0 {
		s.recordCapHit(ctx, account, "messages", now)
	}
	if caps.Bids == 0 {
		s.recordCapHit(ctx, account, "bids", now)
	}
	return caps, err
}

// ActionSendable checks, right before the sender writes to Marktplaats, that
// the claimed action may still go out: ErrActionClaimLost when the claim is
// gone, ErrActionStopped after a stop, a pause, a take-over or the account
// switched off, and ErrActionOverCap for an AI bid that no longer fits the
// spend caps. A bid from a yes or the user's own isn't held to the caps.
func (s *Store) ActionSendable(ctx context.Context, id, claimID string, now time.Time) error {
	if !uuidPattern.MatchString(id) || !uuidPattern.MatchString(claimID) {
		return ErrActionClaimLost
	}
	a, err := s.Queries.SendableAction(ctx, db.SendableActionParams{ID: id, ClaimID: claimID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrActionClaimLost
	}
	if err != nil {
		return err
	}
	if !a.Sendable {
		return ErrActionStopped
	}
	if a.Kind != string(buyer.SendBid) || a.MadeBy != byAI || fromYes(a.SendKey) {
		return nil
	}
	settings, err := spendCaps(ctx, s.Queries, a.UserID)
	if err != nil {
		return err
	}
	for _, c := range []struct {
		cap    *int64
		window time.Duration
	}{{settings.SpendCapDayCents, 24 * time.Hour}, {settings.SpendCapWeekCents, 7 * 24 * time.Hour}} {
		if c.cap == nil {
			continue
		}
		// The bid is sending, so it counts itself.
		sum, err := committed(ctx, s.Queries, a.UserID, now.Add(-c.window), "")
		if err != nil {
			return err
		}
		if sum > *c.cap {
			if err := capHit(ctx, s.Queries, a.UserID, "spend", now); err != nil {
				return err
			}
			return ErrActionOverCap
		}
	}
	return nil
}

// disclosure is the art. 50 line (#71) for the AI's message in n: in its
// first message only, with the account's first name; "" when it was said, or
// it is switched off.
func (s *Store) disclosure(ctx context.Context, q *db.Queries, n *db.Negotiation) (string, error) {
	if s.limits().Disclosure == DisclosureOff {
		return "", nil
	}
	said, err := q.HasAIMessage(ctx, n.ID)
	if err != nil || said {
		return "", err
	}
	settings, _, err := buyerAccount(ctx, q, n.UserID)
	if err != nil {
		return "", err
	}
	return DisclosureLine(settings.FirstName), nil
}

// DisclosureLine is the line that tells the seller an AI wrote the message
// (art. 50 of the EU AI Act, #71), in Dutch: sellers on Marktplaats are.
func DisclosureLine(firstName string) string {
	if name := strings.TrimSpace(firstName); name != "" {
		return "(Dit bericht is opgesteld door de AI-assistent van " + name + ".)"
	}
	return "(Dit bericht is opgesteld door een AI-assistent.)"
}

// SetBuyerEnabled switches the buyer on or off for account (admin): on only
// for an account that may have it. Off pauses its open negotiations like a
// stop; on lets what the switch paused go on, unless something else holds it.
func (s *Store) SetBuyerEnabled(ctx context.Context, admin, account string, on bool, now time.Time) error {
	if !uuidPattern.MatchString(account) || !uuidPattern.MatchString(admin) {
		return ErrBuyerOff
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		allowed, err := q.BuyerAccountAllowed(ctx, account)
		if errors.Is(err, pgx.ErrNoRows) || on && err == nil && !allowed {
			return ErrBuyerOff
		}
		if err != nil {
			return err
		}
		sw, err := lockSwitch(ctx, q, account, now)
		if err != nil {
			return err
		}
		if on == (sw.EnabledAt != nil) {
			return nil
		}
		if on {
			if err := q.SetBuyerEnabled(ctx, db.SetBuyerEnabledParams{UserID: account, EnabledAt: &now, EnabledBy: &admin, Now: now}); err != nil {
				return err
			}
			if err := notice(ctx, q, account, "enabled", nil, now); err != nil {
				return err
			}
			ids, err := q.PausedNegotiationsOf(ctx, account)
			if err != nil {
				return err
			}
			_, err = resumeHeld(ctx, q, ids, byApp, now)
			return err
		}
		if err := q.SetBuyerEnabled(ctx, db.SetBuyerEnabledParams{UserID: account, Now: now}); err != nil {
			return err
		}
		if err := notice(ctx, q, account, "disabled", nil, now); err != nil {
			return err
		}
		ids, err := q.OpenNegotiationsOfUser(ctx, account)
		if err != nil {
			return err
		}
		_, err = pauseAll(ctx, q, ids, PauseByOff, now)
		return err
	})
}

// StopBuyerForAll stops (stop) or resumes the buyer for every account
// (admin). A stop pauses every open negotiation; a resume lets what it paused
// go on, unless something else holds it. Every switched-on account is told.
func (s *Store) StopBuyerForAll(ctx context.Context, admin string, stop bool, now time.Time) error {
	if !uuidPattern.MatchString(admin) {
		return ErrBuyerOff
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		current, err := q.LockBuyerStoppedForAll(ctx)
		if err != nil {
			return err
		}
		if stop == (current != nil) {
			return nil
		}
		kind := "all_resumed"
		if stop {
			kind = "all_stopped"
			if err := q.SetBuyerStoppedForAll(ctx, db.SetBuyerStoppedForAllParams{StoppedAt: &now, StoppedBy: &admin}); err != nil {
				return err
			}
			ids, err := q.AllOpenNegotiations(ctx)
			if err != nil {
				return err
			}
			if _, err := pauseAll(ctx, q, ids, PauseForAll, now); err != nil {
				return err
			}
		} else {
			if err := q.SetBuyerStoppedForAll(ctx, db.SetBuyerStoppedForAllParams{}); err != nil {
				return err
			}
			ids, err := q.PausedNegotiationsOf(ctx, "")
			if err != nil {
				return err
			}
			if _, err := resumeHeld(ctx, q, ids, byApp, now); err != nil {
				return err
			}
		}
		accounts, err := q.BuyerEnabledAccounts(ctx)
		if err != nil {
			return err
		}
		for _, account := range accounts {
			if err := notice(ctx, q, account, kind, nil, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// PauseProductBuyer pauses (pause) or resumes the buyer for one of owner's
// products: its open negotiations pause, and none starts for it.
func (s *Store) PauseProductBuyer(ctx context.Context, owner, watch string, pause bool, now time.Time) error {
	if !uuidPattern.MatchString(owner) || !uuidPattern.MatchString(watch) {
		return ErrNegotiationProduct
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		current, err := q.LockWatchBuyerPause(ctx, db.LockWatchBuyerPauseParams{ID: watch, Owner: owner})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNegotiationProduct
		}
		if err != nil {
			return err
		}
		if pause == (current != nil) {
			return nil
		}
		var at *time.Time
		kind := "product_resumed"
		if pause {
			at, kind = &now, "product_paused"
		}
		if err := q.SetWatchBuyerPaused(ctx, db.SetWatchBuyerPausedParams{ID: watch, PausedAt: at}); err != nil {
			return err
		}
		ids, err := q.OpenNegotiationsOfWatch(ctx, watch)
		if err != nil {
			return err
		}
		if pause {
			_, err = pauseAll(ctx, q, ids, PauseByProduct, now)
		} else {
			_, err = resumeHeld(ctx, q, ids, byUser, now)
		}
		if err != nil {
			return err
		}
		return notice(ctx, q, owner, kind, map[string]any{"watch": watch}, now)
	})
}

// rulesNotice tells the account that a product's max or mode changed, in the
// transaction of the save (#93 Q5): from the next step on, the AI works with
// the new ones.
func rulesNotice(ctx context.Context, q *db.Queries, owner, watch string, before, after config.BuyRules, now time.Time) error {
	if before.Mode == after.Mode && same(before.Price.MaxCents, after.Price.MaxCents) && same(before.BidListings.MaxCents, after.BidListings.MaxCents) &&
		before.BidListings.Allowed == after.BidListings.Allowed && before.PayWithoutYes == after.PayWithoutYes {
		return nil
	}
	return notice(ctx, q, owner, "rules", map[string]any{"watch": watch,
		"mode_before": before.Mode, "mode": after.Mode,
		"max_before": before.Price.MaxCents, "max": after.Price.MaxCents,
		"bid_max_before": before.BidListings.MaxCents, "bid_max": after.BidListings.MaxCents,
		"bid_before": before.BidListings.Allowed, "bid": after.BidListings.Allowed,
		"pay_before": before.PayWithoutYes, "pay": after.PayWithoutYes}, now)
}

// capsNotice tells the account that its spend caps changed.
func capsNotice(ctx context.Context, q *db.Queries, owner string, before, after config.BuyerAccount, now time.Time) error {
	if same(before.SpendCapDayCents, after.SpendCapDayCents) && same(before.SpendCapWeekCents, after.SpendCapWeekCents) {
		return nil
	}
	return notice(ctx, q, owner, "caps", map[string]any{
		"day_before": before.SpendCapDayCents, "day": after.SpendCapDayCents,
		"week_before": before.SpendCapWeekCents, "week": after.SpendCapWeekCents}, now)
}

func same(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

// expireHeldActions fails the actions that waited longer than HeldFor to go
// out (a cap, a stopped session, a rate limit): their text no longer fits
// the thread. The agent wakes and decides again.
func (s *Store) expireHeldActions(ctx context.Context, now time.Time) error {
	before := now.Add(-s.limits().HeldFor)
	held, err := s.Queries.HeldBuyerActions(ctx, before)
	if err != nil {
		return err
	}
	for _, found := range held {
		err := s.InTx(ctx, func(q *db.Queries) error {
			n, err := q.LockNegotiation(ctx, found.NegotiationID)
			if err != nil {
				return err
			}
			a, err := q.LockHeldBuyerAction(ctx, db.LockHeldBuyerActionParams{ID: found.ID, Before: before})
			if errors.Is(err, pgx.ErrNoRows) {
				return errSkip
			}
			if err != nil {
				return err
			}
			return failAction(ctx, q, &n, a, ReasonExpired, now)
		})
		if err != nil && !errors.Is(err, errSkip) {
			return err
		}
	}
	return nil
}

// Why an action failed before it reached Marktplaats (#83): it waited too
// long (expired), the buyer stopped after the claim (stopped), or an AI bid
// no longer fit the spend caps (cap). These count for no cap.
const (
	ReasonExpired = "expired"
	ReasonStopped = "stopped"
	ReasonCap     = "cap"
)

// failAction ends a as failed for reason: the rest of its step is cancelled,
// an open question no longer holds, and the agent wakes. The caller holds n.
func failAction(ctx context.Context, q *db.Queries, n *db.Negotiation, a db.BuyerAction, reason string, now time.Time) error {
	if err := q.FinishBuyerAction(ctx, db.FinishBuyerActionParams{ID: a.ID, Status: "failed", Error: reason, Now: now}); err != nil {
		return err
	}
	if _, err := q.CancelStepActions(ctx, db.CancelStepActionsParams{NegotiationID: n.ID, StepID: a.StepID, Now: now}); err != nil {
		return err
	}
	if err := addEvent(ctx, q, n.ID, event{kind: eventActionFailed, actor: byApp, reason: reason}, now); err != nil {
		return err
	}
	// A pickup's confirmation that didn't go out no longer holds (#81).
	if err := unconfirmedPickup(ctx, q, n, a.StepID, now); err != nil {
		return err
	}
	if err := closeQuestion(ctx, q, n, "superseded", byApp, true, now); err != nil {
		return err
	}
	return wake(ctx, q, n.ID, now, now)
}

// actionRule is what allowed a sent action, for the log: the user's own
// words or composer (user), a yes (yes), or the AI within the rules (auto).
func actionRule(a db.BuyerAction) string {
	switch {
	case strings.HasSuffix(a.SendKey, ":write"), a.MadeBy == byUser:
		return RuleUser
	case fromYes(a.SendKey):
		return RuleYes
	}
	return RuleAuto
}

// UnsureFor is how long the user has to answer whether an unsure action
// arrived.
const UnsureFor = 48 * time.Hour

// askUnsure asks the user to look on Marktplaats whether a went out: its
// answer is unknown, and the AI doesn't go on blind (#83). The caller holds n.
func askUnsure(ctx context.Context, q *db.Queries, n *db.Negotiation, a db.BuyerAction, now time.Time) error {
	fresh, err := q.LockNegotiation(ctx, n.ID)
	if err != nil {
		return err
	}
	*n = fresh
	if !buyer.CanAsk(buyer.State(n.State)) {
		return nil
	}
	what := map[string]string{"message": "het bericht", "bid": "het bod", "withdraw_bid": "het intrekken van het bod"}[a.Kind]
	if what == "" {
		what = "de actie"
	}
	question := buyer.Question{Kind: buyer.AboutUnclear, ExpiresAt: now.Add(UnsureFor), Step: buyer.Step{SeenSeq: n.EventSeq},
		Note: "Het is niet zeker of " + what + " is aangekomen. Kijk het na op Marktplaats en zeg wat de AI moet doen."}
	if err := question.Validate(now); err != nil {
		return err
	}
	step, err := json.Marshal(question.Step)
	if err != nil {
		return err
	}
	_, err = askIn(ctx, q, n, question, step, nil, now)
	return err
}

// askOverCap asks the user about an AI bid the spend caps refused right
// before it went out: a yes places it, as for a price over the max (#83).
// The caller holds n.
func askOverCap(ctx context.Context, q *db.Queries, n *db.Negotiation, a db.BuyerAction, now time.Time) error {
	fresh, err := q.LockNegotiation(ctx, n.ID)
	if err != nil {
		return err
	}
	*n = fresh
	if !buyer.CanAsk(buyer.State(n.State)) || a.AmountCents == nil {
		return nil
	}
	question := buyer.Question{Kind: buyer.AboutPrice, SpendsMoney: true, ExpiresAt: now.Add(UnsureFor),
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: *a.AmountCents}}, SeenSeq: n.EventSeq},
		Note: "Dit bod gaat boven je bestedingslimiet. Mag het toch?"}
	if err := question.Validate(now); err != nil {
		return err
	}
	step, err := json.Marshal(question.Step)
	if err != nil {
		return err
	}
	_, err = askIn(ctx, q, n, question, step, nil, now)
	return err
}

// recordCapHit records, apart from the transaction a cap refused, that the
// cap was hit: a notice once a day per cap, and the metric.
func (s *Store) recordCapHit(ctx context.Context, account, cap string, now time.Time) {
	if err := capHit(context.WithoutCancel(ctx), s.Queries, account, cap, now); err != nil {
		slog.Warn("buyer: a cap hit wasn't recorded", "cap", cap, "error", err)
	}
}

// BuyerLimitsFromEnv reads the caps (#83): BUYER_MESSAGE_DAY_CAP (default 40)
// and BUYER_BID_DAY_CAP (20), each 1 to 1000; BUYER_OPEN_CAP (10, 1 to 100);
// BUYER_HELD_FOR (6h, 10m to 48h); BUYER_AI_DISCLOSURE (first or off). See
// docs/OPERATIONS.md.
func BuyerLimitsFromEnv(getenv func(string) string) (BuyerLimits, error) {
	var l BuyerLimits
	count := func(name string, most int, into *int) error {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > most {
			return fmt.Errorf("%s must be 1 to %d, not %q", name, most, v)
		}
		*into = n
		return nil
	}
	if err := count("BUYER_MESSAGE_DAY_CAP", 1000, &l.Messages); err != nil {
		return l, err
	}
	if err := count("BUYER_BID_DAY_CAP", 1000, &l.Bids); err != nil {
		return l, err
	}
	if err := count("BUYER_OPEN_CAP", 100, &l.Open); err != nil {
		return l, err
	}
	if v := strings.TrimSpace(getenv("BUYER_HELD_FOR")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 10*time.Minute || d > 48*time.Hour {
			return l, fmt.Errorf("BUYER_HELD_FOR must be a duration from 10m to 48h, not %q", v)
		}
		l.HeldFor = d
	}
	switch v := strings.TrimSpace(getenv("BUYER_AI_DISCLOSURE")); v {
	case "", DisclosureFirst, DisclosureOff:
		l.Disclosure = v
	default:
		return l, fmt.Errorf("BUYER_AI_DISCLOSURE must be first or off, not %q", v)
	}
	return l, nil
}
