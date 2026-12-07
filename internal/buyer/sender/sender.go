// Package sender does what the AI buyer queued on Marktplaats, as the user
// (#75): it claims one action at a time per account, sends it over the
// account's session and records what came of it, and it reads the inbox for
// the sellers' answers. It never sends a message or a bid twice: a claim is
// written down before anything goes out, and an answer that doesn't come is
// read back before anything is sent again. See docs/BUYER.md.
package sender

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/store"
)

// Market is what the sender does on Marktplaats. session.Client is one; the
// fake seller's tests have another.
type Market interface {
	Conversations(ctx context.Context) ([]session.Conversation, error)
	Messages(ctx context.Context, conversation string) ([]session.Message, error)
	StartChat(ctx context.Context, itemID, text string) error
	Send(ctx context.Context, conversation, text string) (string, error)
	Bids(ctx context.Context, itemID string) (session.Bids, error)
	PlaceBid(ctx context.Context, itemID string, cents int64) error
	DeleteBid(ctx context.Context, bidID string) error
}

// Sessions gives an account's session (#74). With none, For returns
// session.ErrNeedsLogin.
type Sessions interface {
	For(ctx context.Context, account string) (session.Session, error)
}

// Markets makes a Market of an account's session, its requests paced by p
// (nil: not paced).
func Markets(s Sessions, p *Pacer) func(ctx context.Context, account string) (Market, error) {
	return func(ctx context.Context, account string) (Market, error) {
		sess, err := s.For(ctx, account)
		if err != nil {
			return nil, err
		}
		if p != nil {
			sess = p.Session(sess, account)
		}
		return session.NewClient(sess), nil
	}
}

// NoSessions is Sessions until #74: no account has one.
type NoSessions struct{}

// For returns session.ErrNeedsLogin.
func (NoSessions) For(context.Context, string) (session.Session, error) {
	return nil, session.ErrNeedsLogin
}

// Store is what the sender needs of internal/store.
type Store interface {
	ClaimActionPaced(ctx context.Context, worker string, now time.Time, lease time.Duration, pace store.Pace) (store.ClaimedAction, error)
	FinishAction(ctx context.Context, id, claimID string, result store.ActionResult, now time.Time) error
	ReleaseAction(ctx context.Context, id, claimID string, retryAt time.Time, counted bool) error
	ParkAction(ctx context.Context, id, claimID string, until time.Time) error
	MarktplaatsSession(ctx context.Context, account string) (store.MarktplaatsSession, error)
	SetSessionStatus(ctx context.Context, account string, version int64, status, detail string, now time.Time) (bool, error)
	SetConversation(ctx context.Context, account, negotiation, conversation string) error
	LiftRateLimits(ctx context.Context, now time.Time, pause time.Duration) error
	ChatsToRead(ctx context.Context) ([]store.ChatToRead, error)
	RecordIncoming(ctx context.Context, id string, in store.Incoming, now time.Time) (bool, error)
	RecordListingBids(ctx context.Context, id string, b store.ListingBids, now time.Time) error
	ActionSendable(ctx context.Context, id, claimID string, now time.Time) error
}

// Config is how the sender paces itself. The defaults are #73's starting
// numbers; #83 sets the final caps.
type Config struct {
	Worker string
	// Lease is how long a claim holds an action: above the client's timeout
	// plus the read after it, so a send under way is never taken over.
	Lease time.Duration
	// Gap is the pause after an account's last action, Day its most actions
	// a day, Jitter a random part on top of the pause, like a person's.
	Gap    time.Duration
	Day    int
	Jitter time.Duration
	// Requests is the most requests an account's session sends a Dutch day,
	// the reader's and keep-alives included (#74's session.Manager.DayCap).
	// An action past it waits for the next day.
	Requests int
	// Settle is the wait before reading back an action whose answer didn't
	// come, so Marktplaats shows it.
	Settle time.Duration
	// MaxReleases is how often an action is handed back after an error before
	// it fails; each waits twice as long, from 2 Gap up to Backoff.
	MaxReleases int
	Backoff     time.Duration
	// RateLimitPause is how long a rate-limited session waits before it is
	// ok again on its own.
	RateLimitPause time.Duration
	// Workers is how many accounts act at once; each still one at a time.
	Workers int
}

// Defaults are #73's starting numbers.
var Defaults = Config{Worker: "buyer-sender", Lease: 2 * time.Minute, Gap: 15 * time.Second, Day: 100, Requests: 2000, Jitter: 5 * time.Second, Settle: 3 * time.Second,
	MaxReleases: 5, Backoff: 30 * time.Minute, RateLimitPause: 15 * time.Minute, Workers: 4}

// maxClaims is how often an action that may have gone out is claimed before
// it ends unsure, when reading what came of it keeps failing.
const maxClaims = 6

// Sender sends the queued actions.
type Sender struct {
	Store   Store
	Markets func(ctx context.Context, account string) (Market, error)
	Config  Config
	// Now and Sleep are the clock; tests replace them.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sender) sleep(ctx context.Context, d time.Duration) error {
	if s.Sleep != nil {
		return s.Sleep(ctx, d)
	}
	return Sleep(ctx, d)
}

// Sleep waits d, or until ctx ends.
func Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run sends until ctx ends, with Workers loops of a step, then the pause:
// one slow account doesn't hold up the others.
func (s *Sender) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range max(s.Config.Workers, 1) {
		wg.Go(func() { s.loop(ctx) })
	}
	wg.Wait()
}

func (s *Sender) loop(ctx context.Context) {
	for ctx.Err() == nil {
		did, err := s.Step(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("buyer sender", "error", err)
		}
		wait := s.Config.Gap / 3
		if did {
			wait = 0
		}
		if s.Config.Jitter > 0 {
			wait += rand.N(s.Config.Jitter)
		}
		if s.sleep(ctx, max(wait, time.Second)) != nil {
			return
		}
	}
}

// outcome is what doing a claimed action came to.
type outcome int

const (
	// done: the result is final; record it.
	done outcome = iota
	// unsent: nothing went out; hand the action back.
	unsent
	// unknown: it may have gone out; leave it sending, so the next claim,
	// once its lease ran out, reads first.
	unknown
)

// Step claims one action and does it. did is false when there was none.
func (s *Sender) Step(ctx context.Context) (did bool, err error) {
	now := s.now()
	if s.Config.RateLimitPause > 0 {
		if err := s.Store.LiftRateLimits(ctx, now, s.Config.RateLimitPause); err != nil {
			return false, err
		}
	}
	a, err := s.Store.ClaimActionPaced(ctx, s.Config.Worker, now, s.Config.Lease, store.Pace{Gap: s.Config.Gap, Day: s.Config.Day})
	if errors.Is(err, store.ErrNoAction) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if a.Unsure && a.Attempts > maxClaims {
		actionsTotal.add(string(a.Kind), "failed")
		return true, s.Store.FinishAction(ctx, a.ID, a.ClaimID, store.ActionResult{Error: "unsure"}, s.now())
	}
	// Everything ends a quarter of the lease before it runs out, the session
	// lookup too, so no other claim takes the action over meanwhile.
	end := a.LockedUntil.Add(-s.Config.Lease / 4)
	actx, cancel := context.WithTimeout(ctx, end.Sub(s.now()))
	defer cancel()
	own, err := s.Store.MarktplaatsSession(actx, a.Account)
	if err != nil {
		return true, s.leave(ctx, a, unsent, err, false)
	}
	if own.Version != 0 && own.Status != store.SessionOK {
		// Stopped since the claim (the reader saw it): nothing goes out.
		return true, s.leave(ctx, a, unsent, nil, true)
	}
	market, err := s.Markets(actx, a.Account)
	if err != nil {
		return true, s.stopOr(ctx, a, own.Version, unsent, err)
	}
	if !s.now().Before(end) {
		// The lookup took the lease: hand it back rather than race a new claim.
		return true, s.leave(ctx, a, unsent, nil, true)
	}
	result, out, err := s.act(actx, market, a, own.UserID, now)
	if err != nil {
		return true, s.stopOr(ctx, a, own.Version, out, err)
	}
	if out != done {
		return true, s.leave(ctx, a, out, nil, false)
	}
	actionsTotal.add(string(a.Kind), resultName(result))
	return true, s.Store.FinishAction(ctx, a.ID, a.ClaimID, result, s.now())
}

func resultName(r store.ActionResult) string {
	switch {
	case r.Sent:
		return "sent"
	case r.Error == store.ReasonStopped, r.Error == store.ReasonCap:
		// Held back before it reached Marktplaats (#83): no failure there.
		return "held"
	}
	return "failed"
}

// stopOr stops the account's actions when err is a stop, and leaves the
// action as out says.
func (s *Sender) stopOr(ctx context.Context, a store.ClaimedAction, version int64, out outcome, err error) error {
	if errors.Is(err, session.ErrDayCap) {
		// Nothing went out: the session's requests of the day are used up. The
		// action waits for the next Dutch day, not counted as an error.
		// One that may have gone out (Unsure, or unknown) stays sending,
		// parked until then, and the claim isn't counted: the cap never makes
		// it fail as unsure.
		actionsTotal.add(string(a.Kind), "capped")
		next := session.NextDay(s.now())
		var rerr error
		if out != unsent || a.Unsure {
			rerr = s.Store.ParkAction(ctx, a.ID, a.ClaimID, next)
		} else {
			rerr = s.Store.ReleaseAction(ctx, a.ID, a.ClaimID, next, false)
		}
		if rerr != nil && !errors.Is(rerr, store.ErrActionClaimLost) {
			return rerr
		}
		return nil
	}
	status, stop := session.Stops(err)
	if !stop {
		return s.leave(ctx, a, out, err, false)
	}
	actionsTotal.add(string(a.Kind), "stopped")
	// A session written since it was read (connected again) keeps that.
	if _, serr := s.Store.SetSessionStatus(ctx, a.Account, version, status, "", s.now()); serr != nil && !errors.Is(serr, store.ErrSessionChanged) {
		return errors.Join(serr, s.leave(ctx, a, out, nil, true))
	}
	slog.Warn("buyer sender: the account's session stopped", "account", a.Account, "status", status)
	return s.leave(ctx, a, out, nil, true)
}

// leave hands an action back (unsent) or leaves it sending (unknown). One
// that may have gone out on an earlier claim (Unsure) is never handed back:
// the next claim reads first. After an error the next try waits, longer each
// time, and after MaxReleases the action fails; after a stop (stopped) the
// session holds it, and the release isn't counted.
func (s *Sender) leave(ctx context.Context, a store.ClaimedAction, out outcome, err error, stopped bool) error {
	if out != unsent || a.Unsure {
		return err
	}
	retry := s.now()
	if !stopped {
		most := s.Config.MaxReleases
		if most <= 0 {
			most = Defaults.MaxReleases
		}
		if a.Releases+1 >= most {
			actionsTotal.add(string(a.Kind), "failed")
			if ferr := s.Store.FinishAction(ctx, a.ID, a.ClaimID, store.ActionResult{Error: "error"}, s.now()); ferr != nil && !errors.Is(ferr, store.ErrActionClaimLost) {
				err = errors.Join(err, ferr)
			}
			return err
		}
		retry = retry.Add(s.backoff(a.Releases))
	}
	if rerr := s.Store.ReleaseAction(ctx, a.ID, a.ClaimID, retry, !stopped); rerr != nil && !errors.Is(rerr, store.ErrActionClaimLost) {
		err = errors.Join(err, rerr)
	}
	return err
}

// backoff is the wait after the release-th error: 2 Gap, doubling, up to
// Backoff.
func (s *Sender) backoff(release int) time.Duration {
	d := 2 * max(s.Config.Gap, time.Second)
	for range release {
		if d >= s.Config.Backoff {
			break
		}
		d *= 2
	}
	if s.Config.Backoff > 0 {
		d = min(d, s.Config.Backoff)
	}
	return d
}

// failed is a final failure with a short reason the user sees.
func failed(reason string) (store.ActionResult, outcome, error) {
	return store.ActionResult{Error: reason}, done, nil
}

func sent(id string) (store.ActionResult, outcome, error) {
	return store.ActionResult{Sent: true, ExternalID: id}, done, nil
}

// hold checks, right before anything goes out, that the action still may
// (#83): a stop, a pause, a take-over or the switch since the claim fail it
// as stopped, and an AI bid the spend caps no longer allow as cap; nothing
// of it went out. A store that can't tell hands it back.
func (s *Sender) hold(ctx context.Context, a store.ClaimedAction) (bool, store.ActionResult, outcome, error) {
	err := s.Store.ActionSendable(ctx, a.ID, a.ClaimID, s.now())
	switch {
	case err == nil:
		return false, store.ActionResult{}, done, nil
	case errors.Is(err, store.ErrActionStopped):
		r, out, _ := failed(store.ReasonStopped)
		return true, r, out, nil
	case errors.Is(err, store.ErrActionOverCap):
		r, out, _ := failed(store.ReasonCap)
		return true, r, out, nil
	case errors.Is(err, store.ErrActionClaimLost):
		// Another claim has it now, or it ended: leave it be.
		return true, store.ActionResult{}, unknown, nil
	}
	return true, store.ActionResult{}, unsent, err
}

// act does one action. An error is a stop or a failure to read the store;
// everything Marktplaats decided is in the result.
func (s *Sender) act(ctx context.Context, m Market, a store.ClaimedAction, own string, claimed time.Time) (store.ActionResult, outcome, error) {
	// hold checks before a write; the session checks again right before each
	// write request goes out, after the pacer's wait and the session lock (#83).
	ctx = session.WithWriteCheck(ctx, func(ctx context.Context) error {
		return s.Store.ActionSendable(ctx, a.ID, a.ClaimID, s.now())
	})
	var (
		r   store.ActionResult
		out outcome
		err error
	)
	switch a.Kind {
	case buyer.SendMessage:
		r, out, err = s.message(ctx, m, a, own, claimed)
	case buyer.SendBid:
		r, out, err = s.bid(ctx, m, a, own)
	case buyer.SendWithdrawBid:
		r, out, err = s.withdraw(ctx, m, a, own)
	default:
		return failed("unknown action")
	}
	// The session's check refused the write: that request didn't go out.
	switch {
	case errors.Is(err, store.ErrActionStopped):
		if a.Unsure {
			return failed(store.ReasonUnsure)
		}
		return failed(store.ReasonStopped)
	case errors.Is(err, store.ErrActionOverCap):
		return failed(store.ReasonCap)
	case errors.Is(err, store.ErrActionClaimLost):
		return store.ActionResult{}, unknown, nil
	}
	return r, out, err
}

// message sends a.Text: in the negotiation's chat, or as a new chat on the
// listing. After an unclear answer it reads the chat for its own text; it
// sends again at most once, on a later claim.
func (s *Sender) message(ctx context.Context, m Market, a store.ClaimedAction, own string, claimed time.Time) (store.ActionResult, outcome, error) {
	conv := a.ConversationID
	if a.Unsure || conv == "" {
		found, err := s.chatOf(ctx, m, a)
		if err != nil {
			return store.ActionResult{}, unsent, err
		}
		conv = found
	}
	if a.Unsure {
		if conv != "" {
			// Only what came after it was queued: an earlier message with the
			// same words (a stock line) isn't this one.
			id, ok, err := ownMessage(ctx, m, conv, own, a.Text, queued(a))
			if err != nil {
				return store.ActionResult{}, unknown, err
			}
			if ok {
				return sent(id)
			}
		}
		// Not there: the earlier claim's send didn't arrive. Once more at
		// most; a third claim gives up, unsure.
		if a.Attempts > 2 {
			return failed("unsure")
		}
	}
	if held, r, out, err := s.hold(ctx, a); held {
		if a.Unsure && r.Error == store.ReasonStopped {
			// The earlier claim's send may have arrived: it isn't "nothing
			// went out", so it ends unsure and counts as such.
			return failed(store.ReasonUnsure)
		}
		return r, out, err
	}
	if conv == "" {
		err := m.StartChat(ctx, a.ItemID, a.Text)
		switch {
		case errors.Is(err, session.ErrUnclear):
			return s.readBack(ctx, m, a, own, claimed)
		case errors.Is(err, session.ErrRude):
			return failed("held_rude")
		case errors.Is(err, session.ErrRefused):
			return failed("refused")
		case err != nil:
			return store.ActionResult{}, unsent, err
		}
		// Started; the chat's ID and the message's are read back, best effort.
		if found, err := s.chatOf(ctx, m, a); err == nil && found != "" {
			if id, ok, err := ownMessage(ctx, m, found, own, a.Text, claimed); err == nil && ok {
				return sent(id)
			}
		}
		return sent("")
	}
	id, err := m.Send(ctx, conv, a.Text)
	switch {
	case err == nil:
		return sent(id)
	case errors.Is(err, session.ErrRude):
		// Never sent again with the check off on the app's own.
		return failed("held_rude")
	case errors.Is(err, session.ErrRefused):
		return failed("refused")
	case errors.Is(err, session.ErrUnclear):
		return s.readBack(ctx, m, a, own, claimed)
	}
	return store.ActionResult{}, unsent, err
}

// queued is a little before the action was queued, for a clock that is a
// little off; zero when unknown.
func queued(a store.ClaimedAction) time.Time {
	if a.CreatedAt.IsZero() {
		return time.Time{}
	}
	return a.CreatedAt.Add(-time.Minute)
}

// readBack reads the chat after a message's unclear answer: there, it was
// sent; not there, the next claim decides, after the lease.
func (s *Sender) readBack(ctx context.Context, m Market, a store.ClaimedAction, own string, claimed time.Time) (store.ActionResult, outcome, error) {
	if err := s.sleep(ctx, s.Config.Settle); err != nil {
		return store.ActionResult{}, unknown, err
	}
	conv, err := s.chatOf(ctx, m, a)
	if err != nil || conv == "" {
		return store.ActionResult{}, unknown, err
	}
	id, ok, err := ownMessage(ctx, m, conv, own, a.Text, claimed.Add(-time.Minute))
	if err != nil {
		return store.ActionResult{}, unknown, err
	}
	if ok {
		return sent(id)
	}
	return store.ActionResult{}, unknown, nil
}

// chatOf finds the negotiation's chat by its listing and records it.
func (s *Sender) chatOf(ctx context.Context, m Market, a store.ClaimedAction) (string, error) {
	chats, err := m.Conversations(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range chats {
		if c.ItemID == a.ItemID && c.ID != "" {
			if string(c.ID) != a.ConversationID {
				if err := s.Store.SetConversation(ctx, a.Account, a.NegotiationID, string(c.ID)); err != nil {
					return "", err
				}
			}
			return string(c.ID), nil
		}
	}
	return a.ConversationID, nil
}

// ownMessage looks in a chat for the account's own text, received after
// since (zero: any time). Without the account's user ID only the text counts,
// which errs to "sent": a message is never sent twice, at worst once too few.
func ownMessage(ctx context.Context, m Market, conv, own, text string, since time.Time) (string, bool, error) {
	messages, err := m.Messages(ctx, conv)
	if err != nil {
		return "", false, err
	}
	want := strings.TrimSpace(text)
	for _, msg := range messages {
		if msg.SenderID == session.SystemSender || own != "" && string(msg.SenderID) != own {
			continue
		}
		if !since.IsZero() && msg.At.Before(since) {
			continue
		}
		if strings.TrimSpace(msg.Data.Text) == want {
			return string(msg.ID), true, nil
		}
	}
	return "", false, nil
}

// bid places a.AmountCents. Its answer has no ID: the bid is found by the
// account's own user ID. An unclear bid is never placed again until #73's
// live check confirmed that ID (docs/BUYER.md): it ends unsure.
func (s *Sender) bid(ctx context.Context, m Market, a store.ClaimedAction, own string) (store.ActionResult, outcome, error) {
	if a.Unsure {
		return s.findBid(ctx, m, a, own)
	}
	if held, r, out, err := s.hold(ctx, a); held {
		return r, out, err
	}
	err := m.PlaceBid(ctx, a.ItemID, a.AmountCents)
	switch {
	case err == nil:
		if id, ok := ownBid(ctx, m, a.ItemID, own, a.AmountCents); ok {
			return sent(id)
		}
		return sent("")
	case errors.Is(err, session.ErrRefused):
		return failed("refused")
	case errors.Is(err, session.ErrUnclear):
		if err := s.sleep(ctx, s.Config.Settle); err != nil {
			return store.ActionResult{}, unknown, err
		}
		return s.findBid(ctx, m, a, own)
	}
	return store.ActionResult{}, unsent, err
}

// findBid ends an unclear bid: sent when the account's bid is there, else
// failed as unsure; a stop, the day cap or a read that never went out
// (ErrUnavailable) leaves it for later.
func (s *Sender) findBid(ctx context.Context, m Market, a store.ClaimedAction, own string) (store.ActionResult, outcome, error) {
	if own == "" {
		return failed("unsure")
	}
	bids, err := m.Bids(ctx, a.ItemID)
	if err != nil {
		if _, stop := session.Stops(err); stop || errors.Is(err, session.ErrDayCap) || errors.Is(err, session.ErrUnavailable) {
			return store.ActionResult{}, unknown, err
		}
		return failed("unsure")
	}
	for _, b := range bids.Bids {
		if string(b.User.ID) == own && b.Cents == a.AmountCents {
			return sent(string(b.ID))
		}
	}
	return failed("unsure")
}

func ownBid(ctx context.Context, m Market, item, own string, cents int64) (string, bool) {
	if own == "" {
		return "", false
	}
	bids, err := m.Bids(ctx, item)
	if err != nil {
		return "", false
	}
	for _, b := range bids.Bids {
		if string(b.User.ID) == own && b.Cents == cents {
			return string(b.ID), true
		}
	}
	return "", false
}

// bidThere reads whether the bid with id is still on the listing.
func bidThere(ctx context.Context, m Market, item, id string) (bool, error) {
	bids, err := m.Bids(ctx, item)
	if err != nil {
		return false, err
	}
	for _, b := range bids.Bids {
		if string(b.ID) == id {
			return true, nil
		}
	}
	return false, nil
}

// withdraw takes the account's bids on the listing back. Doing it again is
// safe: a bid that is gone is done.
func (s *Sender) withdraw(ctx context.Context, m Market, a store.ClaimedAction, own string) (store.ActionResult, outcome, error) {
	if own == "" {
		return failed("own_id_unknown")
	}
	bids, err := m.Bids(ctx, a.ItemID)
	if err != nil {
		return store.ActionResult{}, unsent, err
	}
	for _, b := range bids.Bids {
		if string(b.User.ID) != own {
			continue
		}
		if held, r, out, err := s.hold(ctx, a); held {
			return r, out, err
		}
		err := m.DeleteBid(ctx, string(b.ID))
		switch {
		case err == nil:
		case errors.Is(err, session.ErrCantWithdraw):
			return failed("cant_withdraw")
		case errors.Is(err, session.ErrRefused):
			return failed("refused")
		case errors.Is(err, session.ErrUnclear):
			if err := s.sleep(ctx, s.Config.Settle); err != nil {
				return store.ActionResult{}, unknown, err
			}
			// Gone is only what a read shows gone: a failed read leaves it
			// sending, and the next claim takes it back again.
			still, err := bidThere(ctx, m, a.ItemID, string(b.ID))
			if err != nil {
				return store.ActionResult{}, unknown, err
			}
			if still {
				return failed("unsure")
			}
		default:
			return store.ActionResult{}, unknown, err
		}
	}
	return sent("")
}
