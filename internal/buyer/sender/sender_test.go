package sender

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/store"
)

// fakeStore keeps actions, sessions and chats in memory, and claims like the
// store: one sending action per account, none of a stopped session.
type fakeStore struct {
	mu        sync.Mutex
	actions   []*fakeAction
	sessions  map[string]store.MarktplaatsSession
	convs     map[string]string // negotiation -> conversation
	incoming  map[string][]store.Incoming
	finished  []store.ActionResult
	claimedAt time.Time
	clock     func() time.Time
	// raceStop claims also for a stopped session: the stop came after the pick.
	raceStop bool
	convErr  error
	lifted   int
	// bids is the bids the reader recorded, by negotiation.
	bids map[string]store.ListingBids
	// hold answers ActionSendable for an action (#83); nil lets all go.
	hold func(id string) error
}

func (f *fakeStore) RecordListingBids(_ context.Context, id string, b store.ListingBids, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.bids == nil {
		f.bids = map[string]store.ListingBids{}
	}
	f.bids[id] = b
	return nil
}

func (f *fakeStore) ActionSendable(_ context.Context, id, claimID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.actions {
		if a.ID == id && (a.status != "sending" || a.ClaimID != claimID) {
			return store.ErrActionClaimLost
		}
	}
	if f.hold != nil {
		return f.hold(id)
	}
	return nil
}

type fakeAction struct {
	store.ClaimedAction
	status      string // pending, sending, done
	lockedUntil time.Time
	retryAt     time.Time
	result      store.ActionResult
	parked      int
}

func newFakeStore() *fakeStore {
	return &fakeStore{sessions: map[string]store.MarktplaatsSession{}, convs: map[string]string{}, incoming: map[string][]store.Incoming{}}
}

func (f *fakeStore) queue(account, negotiation, item string, kind buyer.SendKind, text string, cents int64) *fakeAction {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := &fakeAction{ClaimedAction: store.ClaimedAction{ID: fmt.Sprint(len(f.actions) + 1), NegotiationID: negotiation, Account: account, ItemID: item, Kind: kind, Text: text, AmountCents: cents}, status: "pending"}
	if f.clock != nil {
		a.CreatedAt = f.clock()
	}
	f.actions = append(f.actions, a)
	return a
}

func (f *fakeStore) ClaimActionPaced(_ context.Context, worker string, now time.Time, lease time.Duration, _ store.Pace) (store.ClaimedAction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	busy := map[string]bool{}
	for _, a := range f.actions {
		if a.status == "sending" && now.Before(a.lockedUntil) {
			busy[a.Account] = true
		}
	}
	for _, a := range f.actions {
		stale := a.status == "sending" && !now.Before(a.lockedUntil)
		if a.status != "pending" && !stale || busy[a.Account] || now.Before(a.retryAt) {
			continue
		}
		if s, ok := f.sessions[a.Account]; ok && s.Status != store.SessionOK && !f.raceStop {
			continue
		}
		a.Unsure = stale
		a.status, a.lockedUntil = "sending", now.Add(lease)
		a.LockedUntil = a.lockedUntil
		a.Attempts++
		a.ClaimID = fmt.Sprintf("claim-%s-%d", a.ID, a.Attempts)
		a.ConversationID = f.convs[a.NegotiationID]
		f.claimedAt = now
		return a.ClaimedAction, nil
	}
	return store.ClaimedAction{}, store.ErrNoAction
}

func (f *fakeStore) find(id, claim string) (*fakeAction, error) {
	for _, a := range f.actions {
		if a.ID == id && a.ClaimID == claim && a.status == "sending" {
			return a, nil
		}
	}
	return nil, store.ErrActionClaimLost
}

func (f *fakeStore) FinishAction(_ context.Context, id, claim string, r store.ActionResult, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.find(id, claim)
	if err != nil {
		return err
	}
	a.status, a.result = "done", r
	f.finished = append(f.finished, r)
	return nil
}

func (f *fakeStore) ReleaseAction(_ context.Context, id, claim string, retryAt time.Time, counted bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.find(id, claim)
	if err != nil {
		return err
	}
	a.status, a.ClaimID, a.retryAt = "pending", "", retryAt
	a.Attempts--
	if counted {
		a.Releases++
	}
	return nil
}

func (f *fakeStore) ParkAction(_ context.Context, id, claim string, until time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, err := f.find(id, claim)
	if err != nil {
		return err
	}
	a.lockedUntil, a.LockedUntil = until, until
	a.Attempts = max(a.Attempts-1, 0)
	a.parked++
	return nil
}

func (f *fakeStore) MarktplaatsSession(_ context.Context, account string) (store.MarktplaatsSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sessions[account]; ok {
		return s, nil
	}
	return store.MarktplaatsSession{Status: store.SessionNeedsLogin}, nil
}

func (f *fakeStore) SetSessionStatus(_ context.Context, account string, version int64, status, detail string, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[account]
	if s.Version != version {
		return false, store.ErrSessionChanged
	}
	s.Status, s.Detail, s.Version = status, detail, s.Version+1
	f.sessions[account] = s
	return status != store.SessionOK, nil
}

func (f *fakeStore) SetConversation(_ context.Context, _, negotiation, conv string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.convErr != nil {
		return f.convErr
	}
	f.convs[negotiation] = conv
	return nil
}

func (f *fakeStore) LiftRateLimits(context.Context, time.Time, time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lifted++
	return nil
}

func (f *fakeStore) ChatsToRead(context.Context) ([]store.ChatToRead, error) { return nil, nil }

func (f *fakeStore) RecordIncoming(_ context.Context, id string, in store.Incoming, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, old := range f.incoming[id] {
		if old.ExternalID == in.ExternalID {
			return false, nil
		}
	}
	f.incoming[id] = append(f.incoming[id], in)
	return true, nil
}

// fakeMarket is one account's Marktplaats: chats by listing and bids. lose
// makes the next change of a kind arrive (or not) and then time out.
type fakeMarket struct {
	mu       sync.Mutex
	own      string
	clock    func() time.Time
	chats    map[string]*session.Conversation // by item
	messages map[string][]session.Message     // by conversation
	bids     map[string][]session.Bid         // by item
	lose     map[string]bool                  // kind -> delivered before the timeout
	fail     map[string]error                 // kind -> error, once
	calls    map[string]int
	seq      int
}

func newFakeMarket(own string, clock func() time.Time) *fakeMarket {
	return &fakeMarket{own: own, clock: clock, chats: map[string]*session.Conversation{}, messages: map[string][]session.Message{},
		bids: map[string][]session.Bid{}, lose: map[string]bool{}, fail: map[string]error{}, calls: map[string]int{}}
}

func (m *fakeMarket) next() string { m.seq++; return fmt.Sprint(m.seq) }

// change counts a change and gives its failure: a set error, or a timeout
// after (delivered) or before it arrived.
func (m *fakeMarket) change(kind string) (deliver bool, err error) {
	m.calls[kind]++
	if err, ok := m.fail[kind]; ok {
		delete(m.fail, kind)
		return false, err
	}
	if delivered, ok := m.lose[kind]; ok {
		delete(m.lose, kind)
		return delivered, session.ErrUnclear
	}
	return true, nil
}

func (m *fakeMarket) Conversations(context.Context) ([]session.Conversation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls["read"]++
	if err, ok := m.fail["read"]; ok {
		delete(m.fail, "read")
		return nil, err
	}
	out := []session.Conversation{}
	for _, c := range m.chats {
		out = append(out, *c)
	}
	return out, nil
}

func (m *fakeMarket) Messages(_ context.Context, conv string) ([]session.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls["read"]++
	if err, ok := m.fail["messages:"+conv]; ok {
		return nil, err
	}
	return append([]session.Message(nil), m.messages[conv]...), nil
}

func (m *fakeMarket) add(conv, sender, text string) {
	msg := session.Message{ID: session.ID("msg-" + m.next()), SenderID: session.ID(sender), At: m.clock()}
	msg.Data.Kind, msg.Data.Text = session.TextMessage, text
	m.messages[conv] = append(m.messages[conv], msg)
}

func (m *fakeMarket) StartChat(ctx context.Context, item, text string) error {
	// The session's check right before the write (#83).
	if err := session.CheckWrite(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	deliver, err := m.change("message")
	if deliver {
		conv := "c-" + item
		m.chats[item] = &session.Conversation{ID: session.ID(conv), ItemID: item, SellerID: "seller"}
		m.add(conv, m.own, text)
	}
	return err
}

func (m *fakeMarket) Send(ctx context.Context, conv, text string) (string, error) {
	// The session's check right before the write (#83).
	if err := session.CheckWrite(ctx); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	deliver, err := m.change("message")
	if deliver {
		m.add(conv, m.own, text)
	}
	if err != nil {
		return "", err
	}
	return string(m.messages[conv][len(m.messages[conv])-1].ID), nil
}

func (m *fakeMarket) Bids(_ context.Context, item string) (session.Bids, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls["read"]++
	if err, ok := m.fail["bids"]; ok {
		delete(m.fail, "bids")
		return session.Bids{}, err
	}
	return session.Bids{Bids: append([]session.Bid(nil), m.bids[item]...)}, nil
}

func (m *fakeMarket) PlaceBid(ctx context.Context, item string, cents int64) error {
	if err := session.CheckWrite(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	deliver, err := m.change("bid")
	if deliver {
		b := session.Bid{ID: session.ID("bid-" + m.next()), Cents: cents, At: m.clock()}
		b.User.ID = session.ID(m.own)
		m.bids[item] = append(m.bids[item], b)
	}
	return err
}

func (m *fakeMarket) DeleteBid(ctx context.Context, id string) error {
	if err := session.CheckWrite(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	deliver, err := m.change("withdraw")
	if deliver {
		for item, bids := range m.bids {
			for i, b := range bids {
				if string(b.ID) == id {
					m.bids[item] = append(bids[:i], bids[i+1:]...)
				}
			}
		}
	}
	return err
}

// world is a sender over a fake store and markets, on a clock the test moves.
type world struct {
	t       *testing.T
	st      *fakeStore
	markets map[string]*fakeMarket
	now     time.Time
	s       *Sender
	noneFor map[string]error
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, st: newFakeStore(), markets: map[string]*fakeMarket{}, now: time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC), noneFor: map[string]error{}}
	w.st.clock = func() time.Time { return w.now }
	w.s = &Sender{Store: w.st, Config: Defaults, Now: func() time.Time { return w.now },
		Sleep: func(_ context.Context, d time.Duration) error { w.now = w.now.Add(d); return nil },
		Markets: func(_ context.Context, account string) (Market, error) {
			if err := w.noneFor[account]; err != nil {
				return nil, err
			}
			return w.markets[account], nil
		}}
	return w
}

func (w *world) account(name string) *fakeMarket {
	m := newFakeMarket("me-"+name, func() time.Time { return w.now })
	w.markets[name] = m
	w.st.sessions[name] = store.MarktplaatsSession{Status: store.SessionOK, UserID: "me-" + name, Version: 1}
	return m
}

func (w *world) step() bool {
	w.t.Helper()
	did, err := w.s.Step(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	return did
}

func TestFirstMessageStartsTheChat(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi, is hij er nog?", 0)
	w.step()
	if a.status != "done" || !a.result.Sent || a.result.ExternalID == "" {
		t.Fatalf("got %+v", a)
	}
	if w.st.convs["n1"] != "c-m1" {
		t.Errorf("the chat is recorded: %q", w.st.convs["n1"])
	}
	b := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	if !b.result.Sent || m.calls["message"] != 2 || len(m.messages["c-m1"]) != 2 {
		t.Fatalf("the second message goes in the chat: %+v %v", b.result, m.calls)
	}
}

// The test #75 asks for: a timeout doesn't lead to a second send.
func TestATimeoutAfterDeliveryIsNotSentAgain(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.lose["message"] = true
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	if !a.result.Sent || a.result.ExternalID == "" {
		t.Fatalf("read back as sent: %+v", a)
	}
	for range 3 {
		w.step()
	}
	if m.calls["message"] != 1 || len(m.messages["c-m1"]) != 1 {
		t.Errorf("sent %d times, %d in the chat", m.calls["message"], len(m.messages["c-m1"]))
	}
}

func TestATimeoutBeforeDeliveryIsSentOnceMore(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.lose["message"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	if a.status != "sending" {
		t.Fatalf("unclear and not there: left sending for the lease, got %q", a.status)
	}
	if w.step() {
		t.Fatal("the account waits while the lease runs")
	}
	w.now = w.now.Add(Defaults.Lease)
	w.step()
	if !a.result.Sent || m.calls["message"] != 2 || len(m.messages["c-m1"]) != 1 {
		t.Errorf("one more send, one message: %+v %v %d", a.result, m.calls, len(m.messages["c-m1"]))
	}
}

func TestAMessageGivesUpAfterOneResend(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	for range 3 {
		m.lose["message"] = false
		w.step()
		w.now = w.now.Add(Defaults.Lease)
	}
	if a.status != "done" || a.result.Sent || a.result.Error != "unsure" || m.calls["message"] != 2 {
		t.Errorf("got %+v after %d sends", a.result, m.calls["message"])
	}
}

// A stop, a pause or a lowered cap between the claim and the send: nothing
// goes out, and the action fails with why (#83).
func TestHeldRightBeforeTheSend(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{{store.ErrActionStopped, "stopped"}, {store.ErrActionOverCap, "cap"}} {
		w := newWorld(t)
		m := w.account("a")
		w.st.hold = func(string) error { return c.err }
		a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
		b := w.st.queue("a", "n2", "m2", buyer.SendBid, "", 2500)
		w.step()
		w.step()
		if a.result.Sent || a.result.Error != c.want || b.result.Sent || b.result.Error != c.want || m.calls["message"]+m.calls["bid"]+m.calls["withdraw"] != 0 {
			t.Fatalf("%v: %+v %+v, calls %v", c.err, a.result, b.result, m.calls)
		}
	}
}

// A stop before the resend of an unsure message: it isn't sent again, and it
// ends unsure, not stopped, since the first send may have arrived.
func TestAStopBeforeAnUnsureResend(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	// A timeout before delivery: the claim ends unsure.
	m.lose["message"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	w.now = w.now.Add(Defaults.Lease)
	w.st.hold = func(string) error { return store.ErrActionStopped }
	w.step()
	if a.result.Sent || a.result.Error != store.ReasonUnsure || m.calls["message"] != 1 {
		t.Fatalf("got %+v after %d sends", a.result, m.calls["message"])
	}
}

// A stop that comes after the sender's check, while the write waits its
// turn: the session's own check right before the request refuses it, and
// nothing goes out (#83).
func TestAStopWhileTheWriteWaits(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{{store.ErrActionStopped, "stopped"}, {store.ErrActionOverCap, "cap"}} {
		w := newWorld(t)
		m := w.account("a")
		checks := 0
		w.st.hold = func(string) error {
			if checks++; checks > 1 {
				return c.err
			}
			return nil
		}
		a := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2500)
		w.step()
		if a.result.Sent || a.result.Error != c.want || m.calls["bid"] != 0 || checks != 2 {
			t.Fatalf("%v: %+v, calls %v, %d checks", c.err, a.result, m.calls, checks)
		}
	}
}

func TestBids(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	a := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2500)
	w.step()
	if !a.result.Sent || a.result.ExternalID == "" {
		t.Fatalf("placed: %+v", a.result)
	}
	// Delivered, then a timeout: found by the account's own ID.
	m.lose["bid"] = true
	b := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2700)
	w.step()
	if !b.result.Sent || m.calls["bid"] != 2 {
		t.Fatalf("read back: %+v %v", b.result, m.calls)
	}
	// Not delivered: never placed again, it ends unsure.
	m.lose["bid"] = false
	c := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2900)
	for range 3 {
		w.step()
		w.now = w.now.Add(Defaults.Lease)
	}
	if c.result.Sent || c.result.Error != "unsure" || m.calls["bid"] != 3 {
		t.Errorf("an unclear bid isn't placed twice: %+v %v", c.result, m.calls)
	}
	// Taking them back.
	d := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if !d.result.Sent || len(m.bids["m1"]) != 0 {
		t.Errorf("withdrawn: %+v %v", d.result, m.bids["m1"])
	}
}

func TestAnUnclearBidWithoutTheOwnIDEndsUnsure(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.sessions["a"] = store.MarktplaatsSession{Status: store.SessionOK, Version: 1}
	m.lose["bid"] = true
	a := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2500)
	w.step()
	if a.result.Sent || a.result.Error != "unsure" || m.calls["bid"] != 1 {
		t.Errorf("got %+v", a.result)
	}
	b := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if b.result.Sent || b.result.Error != "own_id_unknown" {
		t.Errorf("withdraw: %+v", b.result)
	}
}

// A blocked session stops all of its account's actions within one step;
// another account goes on.
func TestABlockedSessionStopsItsAccount(t *testing.T) {
	w := newWorld(t)
	ma := w.account("a")
	mb := w.account("b")
	w.st.convs["n1"], w.st.convs["n2"] = "c-m1", "c-m2"
	ma.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1"}
	mb.chats["m2"] = &session.Conversation{ID: "c-m2", ItemID: "m2"}
	ma.fail["message"] = session.ErrBlocked
	a1 := w.st.queue("a", "n1", "m1", buyer.SendMessage, "een", 0)
	a2 := w.st.queue("a", "n1", "m1", buyer.SendMessage, "twee", 0)
	b1 := w.st.queue("b", "n2", "m2", buyer.SendMessage, "drie", 0)
	w.step()
	if w.st.sessions["a"].Status != store.SessionBlocked {
		t.Fatalf("status %q", w.st.sessions["a"].Status)
	}
	if a1.status != "pending" || a1.Attempts != 0 {
		t.Errorf("handed back unsent: %q %d", a1.status, a1.Attempts)
	}
	for w.step() {
	}
	if !b1.result.Sent || a2.status != "pending" || ma.calls["message"] != 1 {
		t.Errorf("b sends, a waits: %+v %q %v", b1.result, a2.status, ma.calls)
	}
}

func TestNoSessionIsNeedsLogin(t *testing.T) {
	w := newWorld(t)
	w.account("a")
	w.noneFor["a"] = session.ErrNeedsLogin
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "hoi", 0)
	w.step()
	if w.st.sessions["a"].Status != store.SessionNeedsLogin || a.status != "pending" {
		t.Errorf("%q %q", w.st.sessions["a"].Status, a.status)
	}
	if w.step() {
		t.Error("nothing more is claimed for the account")
	}
}

func TestAStopAfterAnUnclearSendLeavesItSending(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1"}
	m.lose["message"] = false
	m.fail["read"] = session.ErrRateLimited
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "hoi", 0)
	w.step()
	if a.status != "sending" || w.st.sessions["a"].Status != store.SessionRateLimited {
		t.Errorf("it may have gone out: left sending, %q %q", a.status, w.st.sessions["a"].Status)
	}
}

func TestRudeLanguageIsNeverSentAgain(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1"}
	m.fail["message"] = fmt.Errorf("send: %w", session.ErrRude)
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "...", 0)
	w.step()
	if a.result.Sent || a.result.Error != "held_rude" || m.calls["message"] != 1 {
		t.Errorf("got %+v", a.result)
	}
}

// The reader passes on the seller's text messages only, once each, and stops
// an account whose session stopped.
func TestReader(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller", Unread: 1}
	m.add("c-m1", "me-a", "Hoi")
	m.add("c-m1", "seller", "Ja, hij is er nog")
	m.add("c-m1", string(session.SystemSender), "Let op: betaal nooit vooraf")
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1", OwnUserID: "me-a"}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	ctx := context.Background()
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	if got := w.st.incoming["n1"]; len(got) != 1 || got[0].Text != "Ja, hij is er nog" || w.st.convs["n1"] != "c-m1" {
		t.Fatalf("incoming %+v, chat %q", got, w.st.convs["n1"])
	}
	reads := m.calls["read"]
	if err := r.Round(ctx); err != nil || m.calls["read"] != reads {
		t.Errorf("not due yet: %v %d", err, m.calls["read"]-reads)
	}
	w.now = w.now.Add(r.Busy)
	m.fail["read"] = session.ErrChallenge
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	if w.st.sessions["a"].Status != store.SessionChallenged {
		t.Errorf("a challenge stops the account: %q", w.st.sessions["a"].Status)
	}
}

type chatStore struct {
	*fakeStore
	chats []store.ChatToRead
}

func (c *chatStore) ChatsToRead(context.Context) ([]store.ChatToRead, error) {
	out := []store.ChatToRead{}
	for _, chat := range c.chats {
		if s := c.sessions[chat.Account]; s.Status == store.SessionOK {
			chat.ConversationID, chat.SessionVersion = c.convs[chat.NegotiationID], s.Version
			out = append(out, chat)
		}
	}
	return out, nil
}

func TestFormatMetrics(t *testing.T) {
	actionsTotal.add("message", "sent")
	out := FormatMetrics()
	if !strings.Contains(out, `mm_buyer_actions_total{kind="message",result="sent"}`) {
		t.Errorf("got %s", out)
	}
}

// An action that may have gone out on an earlier claim is never handed back,
// also when the read before it fails: the next claim reads first again.
func TestAnUnsureClaimIsNeverHandedBack(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.lose["message"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	w.now = w.now.Add(Defaults.Lease)
	m.fail["read"] = fmt.Errorf("marktplaats: status 500")
	if _, err := w.s.Step(context.Background()); err == nil {
		t.Fatal("the read failed")
	}
	if a.status != "sending" || !a.Unsure {
		t.Fatalf("left sending: %q %v", a.status, a.Unsure)
	}
	// The claim that couldn't read counts: the next one reads, finds nothing
	// and ends it unsure rather than sending a third time.
	w.now = w.now.Add(Defaults.Lease)
	w.step()
	if a.result.Sent || a.result.Error != "unsure" || m.calls["message"] != 1 {
		t.Errorf("read first, never twice: %+v %v", a.result, m.calls)
	}
	// Reads that keep failing end it, unsure.
	b := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Nog iets", 0)
	m.lose["message"] = false
	w.step()
	for range maxClaims + 1 {
		w.now = w.now.Add(Defaults.Lease)
		m.fail["read"] = fmt.Errorf("marktplaats: status 500")
		_, _ = w.s.Step(context.Background())
	}
	if b.status != "done" || b.result.Error != "unsure" {
		t.Errorf("gives up: %q %+v", b.status, b.result)
	}
}

// A failing read before anything went out hands the action back, to try
// again later, longer each time, and fails it after MaxReleases.
func TestAFailingReadWaitsAndGivesUp(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	m.fail["read"] = fmt.Errorf("marktplaats: status 500")
	_, _ = w.s.Step(context.Background())
	if a.status != "pending" || a.Releases != 1 || !a.retryAt.Equal(w.now.Add(2*Defaults.Gap)) {
		t.Fatalf("handed back for later: %q %d %s", a.status, a.Releases, a.retryAt.Sub(w.now))
	}
	if w.step() {
		t.Fatal("not before its retry")
	}
	var waits []time.Duration
	for a.status == "pending" {
		waits = append(waits, a.retryAt.Sub(w.now))
		w.now = a.retryAt
		m.fail["read"] = fmt.Errorf("marktplaats: status 500")
		_, _ = w.s.Step(context.Background())
	}
	if a.result.Error != "error" || len(waits) != Defaults.MaxReleases-1 || waits[1] != 2*waits[0] || m.calls["message"] != 0 {
		t.Errorf("fails after %d tries: %+v %v", len(waits)+1, a.result, waits)
	}
	if d := w.s.backoff(20); d != Defaults.Backoff {
		t.Errorf("the longest wait: %s", d)
	}
}

// A session past its requests of the day holds the action until the next
// Dutch day, without counting it as an error or a stop.
func TestADayCapWaitsForTheNextDay(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	m.fail["read"] = session.ErrDayCap
	_, _ = w.s.Step(context.Background())
	if a.status != "pending" || a.Releases != 0 || !a.retryAt.Equal(session.NextDay(w.now)) {
		t.Fatalf("held for the next day: %q %d %s", a.status, a.Releases, a.retryAt)
	}
	if st := w.st.sessions["a"].Status; st != "" && st != store.SessionOK {
		t.Errorf("a day cap is no stop: %q", st)
	}
}

// One that may have gone out waits out the day cap sending, its claim not
// counted: the cap never ends it as unsure, however long it lasts.
func TestAnUnsureActionWaitsOutTheDayCap(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.lose["message"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Ik bied 250", 0)
	w.step()
	for range maxClaims + 2 {
		w.now = w.now.Add(Defaults.Lease)
		m.fail["read"] = session.ErrDayCap
		_, _ = w.s.Step(context.Background())
		w.now = session.NextDay(w.now)
	}
	if a.status != "sending" || a.parked != maxClaims+2 || a.Attempts != 1 || !a.lockedUntil.Equal(w.now) {
		t.Fatalf("parked: %q %d claims %d until %s", a.status, a.parked, a.Attempts, a.lockedUntil)
	}
	// The cap used up none of its claims: the read finds the lost message
	// wasn't there, and it goes once more, as after any lost send.
	delete(m.fail, "read")
	w.step()
	if a.status != "done" || !a.result.Sent || m.calls["message"] != 2 {
		t.Errorf("read after the cap: %q %+v %v", a.status, a.result, m.calls)
	}
}

// A bid check that never went out (the day cap, ErrUnavailable) leaves the
// bid unclear, not failed as unsure.
func TestABidCheckThatNeverWentOutWaits(t *testing.T) {
	for _, cause := range []error{session.ErrDayCap, fmt.Errorf("%w: paced", session.ErrUnavailable)} {
		w := newWorld(t)
		m := w.account("a")
		m.fail["bids"] = cause
		a := w.st.queue("a", "n1", "m1", buyer.SendBid, "", 2500)
		_, out, err := w.s.findBid(context.Background(), m, a.ClaimedAction, "me-a")
		if out != unknown || !errors.Is(err, cause) {
			t.Errorf("%v: %v %v", cause, out, err)
		}
	}
}

func TestARudeFirstMessageIsNotSentAgain(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	m.fail["message"] = fmt.Errorf("asq: %w", session.ErrRude)
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "...", 0)
	w.step()
	if a.status != "done" || a.result.Error != "held_rude" || m.calls["message"] != 1 {
		t.Errorf("got %q %+v", a.status, a.result)
	}
}

// deadlined records the deadline of a send.
type deadlined struct {
	*fakeMarket
	deadline time.Time
	ok       bool
}

func (d *deadlined) Send(ctx context.Context, conv, text string) (string, error) {
	d.deadline, d.ok = ctx.Deadline()
	return d.fakeMarket.Send(ctx, conv, text)
}

// Doing an action ends well within its lease.
func TestTheActionEndsWithinItsLease(t *testing.T) {
	w := newWorld(t)
	m := &deadlined{fakeMarket: w.account("a")}
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1"}
	w.s.Markets = func(context.Context, string) (Market, error) { return m, nil }
	w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	start := time.Now()
	w.step()
	if !m.ok || m.deadline.Sub(start) > Defaults.Lease*3/4+time.Second {
		t.Errorf("deadline %v in %s", m.ok, m.deadline.Sub(start))
	}
}

// One chat that can't be read is skipped; the account's other chats are
// read, and the account doesn't back off.
func TestOneBadChatDoesntStopTheOthers(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller", Unread: 1}
	m.chats["m2"] = &session.Conversation{ID: "c-m2", ItemID: "m2", SellerID: "seller", Unread: 1}
	m.add("c-m2", "seller", "Ja")
	m.fail["messages:c-m1"] = fmt.Errorf("%w: status 404", session.ErrRefused)
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{
		{NegotiationID: "n0", Account: "a", ItemID: "gone"},
		{NegotiationID: "n1", Account: "a", ItemID: "m1"},
		{NegotiationID: "n2", Account: "a", ItemID: "m2"},
	}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	if err := r.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.st.incoming["n2"]) != 1 || r.wait["a"] != r.Busy || !r.missing["n0"] {
		t.Errorf("incoming %v, wait %s, missing %v", w.st.incoming, r.wait["a"], r.missing)
	}
}

// A stock line sent before the action was queued isn't taken for it.
func TestAStockLineIsNotTakenForTheResend(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.convs["n1"] = "c-m1"
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.add("c-m1", "me-a", "Is het nog beschikbaar?")
	w.now = w.now.Add(time.Hour)
	m.lose["message"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Is het nog beschikbaar?", 0)
	w.step()
	w.now = w.now.Add(Defaults.Lease)
	w.step()
	if !a.result.Sent || m.calls["message"] != 2 || len(m.messages["c-m1"]) != 2 {
		t.Errorf("sent once more: %+v %v %d", a.result, m.calls, len(m.messages["c-m1"]))
	}
}

func TestFromSeller(t *testing.T) {
	msg := func(sender string) session.Message { return session.Message{SenderID: session.ID(sender)} }
	withSeller := session.Conversation{SellerID: "seller"}
	noSeller := session.Conversation{}
	for _, tc := range []struct {
		name string
		msg  session.Message
		c    session.Conversation
		own  string
		want bool
	}{
		{"the seller", msg("seller"), withSeller, "", true},
		{"the account, seller known", msg("me"), withSeller, "", false},
		{"Marktplaats", msg(string(session.SystemSender)), noSeller, "me", false},
		{"no seller ID, own known", msg("other"), noSeller, "me", true},
		{"no seller ID, own", msg("me"), noSeller, "me", false},
		{"neither ID", msg("me"), noSeller, "", false},
	} {
		if got := fromSeller(tc.msg, tc.c, tc.own); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

func TestCantWithdraw(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	b := session.Bid{ID: "bid-1", Cents: 2500}
	b.User.ID = "me-a"
	m.bids["m1"] = []session.Bid{b}
	m.fail["withdraw"] = session.ErrCantWithdraw
	a := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	w.step()
	if a.result.Error != "cant_withdraw" {
		t.Errorf("got %+v", a.result)
	}
}

func TestFromEnv(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	c, read, err := FromEnv(env(nil))
	if err != nil || c != Defaults || read != ReadGap {
		t.Fatalf("defaults: %+v %s %v", c, read, err)
	}
	c, read, err = FromEnv(env(map[string]string{"BUYER_SEND_GAP": "30s", "BUYER_SEND_DAY_CAP": "40", "BUYER_READ_GAP": "15s", "BUYER_SESSION_DAY_REQUESTS": "500"}))
	if err != nil || c.Gap != 30*time.Second || c.Day != 40 || c.Requests != 500 || read != 15*time.Second {
		t.Fatalf("set: %+v %s %v", c, read, err)
	}
	for _, bad := range []map[string]string{{"BUYER_SEND_GAP": "1s"}, {"BUYER_SEND_GAP": "soon"}, {"BUYER_READ_GAP": "1s"}, {"BUYER_SEND_DAY_CAP": "0"}, {"BUYER_SEND_DAY_CAP": "5000"}, {"BUYER_SESSION_DAY_REQUESTS": "50"}, {"BUYER_SESSION_DAY_REQUESTS": "many"}} {
		if _, _, err := FromEnv(env(bad)); err == nil {
			t.Errorf("%v is taken", bad)
		}
	}
}

// A stop the reader wrote after the claim was picked: nothing goes out, and
// the action waits for the session, not counted as a release.
func TestAStopSinceTheClaimSendsNothing(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.st.raceStop = true
	s := w.st.sessions["a"]
	s.Status = store.SessionBlocked
	w.st.sessions["a"] = s
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	w.step()
	if a.status != "pending" || a.Releases != 0 || m.calls["message"] != 0 || m.calls["read"] != 0 {
		t.Errorf("handed back unsent: %q %d %v", a.status, a.Releases, m.calls)
	}
	if w.st.lifted == 0 {
		t.Error("rate limits are lifted before a claim")
	}
}

// A session lookup that takes the lease: the action is handed back, not
// sent after another claim may have taken it.
func TestASlowLookupHandsTheActionBack(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	w.s.Markets = func(context.Context, string) (Market, error) {
		w.now = w.now.Add(Defaults.Lease)
		return m, nil
	}
	a := w.st.queue("a", "n1", "m1", buyer.SendMessage, "Hoi", 0)
	w.step()
	if a.status != "pending" || m.calls["message"] != 0 {
		t.Errorf("not sent: %q %v", a.status, m.calls)
	}
}

// After an unclear withdrawal, a read that fails proves nothing: it stays
// sending, and the next claim takes the bid back again.
func TestAnUnclearWithdrawalNeedsARead(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	b := session.Bid{ID: "bid-1", Cents: 2500}
	b.User.ID = "me-a"
	m.bids["m1"] = []session.Bid{b}
	m.lose["withdraw"] = false
	a := w.st.queue("a", "n1", "m1", buyer.SendWithdrawBid, "", 0)
	// The first Bids read finds the bid; the one after the delete fails.
	orig := w.s.Sleep
	w.s.Sleep = func(ctx context.Context, d time.Duration) error {
		m.fail["bids"] = fmt.Errorf("marktplaats: status 500")
		return orig(ctx, d)
	}
	_, _ = w.s.Step(context.Background())
	if a.status != "sending" || a.result.Sent {
		t.Fatalf("left sending: %q %+v", a.status, a.result)
	}
	w.now = w.now.Add(Defaults.Lease)
	w.s.Sleep = orig
	w.step()
	if !a.result.Sent || len(m.bids["m1"]) != 0 || m.calls["withdraw"] != 2 {
		t.Errorf("taken back on the next claim: %+v %v %v", a.result, m.bids["m1"], m.calls)
	}
}

// counting is a store whose claims wait for each other: Run's workers
// claim at the same time.
type counting struct {
	*fakeStore
	mu      sync.Mutex
	n, most int
	all     chan struct{}
}

func (c *counting) ClaimActionPaced(ctx context.Context, worker string, now time.Time, lease time.Duration, pace store.Pace) (store.ClaimedAction, error) {
	c.mu.Lock()
	c.n++
	c.most = max(c.most, c.n)
	if c.n == 3 {
		close(c.all)
	}
	c.mu.Unlock()
	select {
	case <-c.all:
	case <-ctx.Done():
	}
	c.mu.Lock()
	c.n--
	c.mu.Unlock()
	<-ctx.Done()
	return store.ClaimedAction{}, store.ErrNoAction
}

// Run's workers act at once, so one slow account doesn't hold up the others.
func TestRunHasWorkers(t *testing.T) {
	st := &counting{fakeStore: newFakeStore(), all: make(chan struct{})}
	config := Defaults
	config.Workers = 3
	s := &Sender{Store: st, Config: config}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	select {
	case <-st.all:
	case <-time.After(5 * time.Second):
		t.Fatal("not three claims at once")
	}
	cancel()
	<-done
}

// The reader passes on only what came after the negotiation started, oldest
// first, and reads a chat again until its last message shows.
func TestOldAndNewMessages(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	start := w.now
	m.add("c-m1", "seller", "Een oud gesprek")
	w.now = w.now.Add(time.Hour)
	since := w.now
	w.now = w.now.Add(time.Minute)
	m.add("c-m1", "seller", "Eerste")
	w.now = w.now.Add(time.Minute)
	m.add("c-m1", "seller", "Tweede")
	// The API answers newest first.
	msgs := m.messages["c-m1"]
	m.messages["c-m1"] = []session.Message{msgs[2], msgs[1], msgs[0]}
	conv := &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller", Unread: 3}
	conv.LastMessage = &struct {
		ID       session.ID `json:"id"`
		SenderID session.ID `json:"senderId"`
		At       time.Time  `json:"receivedDate"`
	}{ID: msgs[2].ID}
	m.chats["m1"] = conv
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1", Since: since}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	ctx := context.Background()
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	got := w.st.incoming["n1"]
	if len(got) != 2 || got[0].Text != "Eerste" || got[1].Text != "Tweede" {
		t.Fatalf("incoming %+v (start %s)", got, start)
	}
	// Still unread on Marktplaats, nothing new: not read again.
	reads := m.calls["read"]
	w.now = w.now.Add(r.Quiet)
	if err := r.Round(ctx); err != nil || m.calls["read"] != reads+1 {
		t.Errorf("only the inbox is read: %v %d", err, m.calls["read"]-reads)
	}
	// A new last message the chat doesn't show yet: read again next time.
	w.now = w.now.Add(r.Quiet)
	conv.LastMessage.ID = "msg-later"
	if err := r.Round(ctx); err != nil {
		t.Fatal(err)
	}
	reads = m.calls["read"]
	w.now = w.now.Add(r.Quiet)
	if err := r.Round(ctx); err != nil || m.calls["read"] != reads+2 {
		t.Errorf("the chat is read again: %v %d", err, m.calls["read"]-reads)
	}
}

// slowMarket's inbox read waits until its deadline.
type slowMarket struct{ *fakeMarket }

func (s slowMarket) Conversations(ctx context.Context) ([]session.Conversation, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// One slow account doesn't hold up another, and its time is limited; a
// failing stop write is logged, not the end of the round.
func TestOneSlowAccountDoesntHoldUpTheOthers(t *testing.T) {
	w := newWorld(t)
	w.account("a")
	mb := w.account("b")
	mb.chats["m2"] = &session.Conversation{ID: "c-m2", ItemID: "m2", SellerID: "seller", Unread: 1}
	mb.add("c-m2", "seller", "Ja")
	markets := w.s.Markets
	w.s.Markets = func(ctx context.Context, account string) (Market, error) {
		if account == "a" {
			return slowMarket{w.markets["a"]}, nil
		}
		return markets(ctx, account)
	}
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1"}, {NegotiationID: "n2", Account: "b", ItemID: "m2"}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	r.AccountLimit = 200 * time.Millisecond
	start := time.Now()
	if err := r.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.st.incoming["n2"]) != 1 || time.Since(start) > 3*time.Second {
		t.Errorf("b read: %v in %s", w.st.incoming, time.Since(start))
	}
}

// The bids of a listing are read every BidsEvery, not every round; a chat
// whose ID can't be written is skipped.
func TestBidsAreReadNowAndThen(t *testing.T) {
	w := newWorld(t)
	m := w.account("a")
	m.chats["m1"] = &session.Conversation{ID: "c-m1", ItemID: "m1", SellerID: "seller"}
	m.chats["m2"] = &session.Conversation{ID: "c-m2", ItemID: "m2", SellerID: "seller"}
	w.st.convs["n1"] = "c-m1"
	chats := &chatStore{fakeStore: w.st, chats: []store.ChatToRead{{NegotiationID: "n1", Account: "a", ItemID: "m1", OwnUserID: "me-a", HasBid: true}, {NegotiationID: "n2", Account: "a", ItemID: "m2"}}}
	r := &Reader{Store: chats, Markets: w.s.Markets, Now: func() time.Time { return w.now }}
	ReaderDefaults(r)
	w.st.convErr = fmt.Errorf("an odd ID")
	ctx := context.Background()
	bidReads := func() int { return len(r.bidsAt) }
	if err := r.Round(ctx); err != nil || bidReads() != 1 || r.wait["a"] == r.Backoff {
		t.Fatalf("round: %v %d %s", err, bidReads(), r.wait["a"])
	}
	at := r.bidsAt["n1"]
	w.now = w.now.Add(r.Busy)
	if err := r.Round(ctx); err != nil || !r.bidsAt["n1"].Equal(at) {
		t.Errorf("bids read again too soon: %v", err)
	}
	w.now = w.now.Add(r.BidsEvery)
	if err := r.Round(ctx); err != nil || r.bidsAt["n1"].Equal(at) {
		t.Errorf("bids not read again: %v", err)
	}
}
