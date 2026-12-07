package fakemp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/marktplaats/session"
)

// conversationPrefix makes a listing's chat ID: one chat per listing.
const conversationPrefix = "c-"

// bidStep is how far the lowest bid lies above the highest: a guess, as in
// #73's bids-list fixture (2600 over a bid of 2500).
const bidStep = 100

// User is the fake as #75's sender and inbox reader see it: what
// session.Client does as the signed-in user, in session's types and errors,
// so the sender's Market is the fake. The buyer's own user ID is Us, the
// seller's Seller. LoseNext and FailNextRead are kept on the Market, so
// every User of it shares them. Its methods are safe to call at once.
type User struct {
	m *Market
}

// Change is a kind of change whose answer LoseNext can lose.
type Change string

// The changes the user makes.
const (
	ChangeMessage  Change = "message"
	ChangeBid      Change = "bid"
	ChangeWithdraw Change = "withdraw"
)

// AsUser returns the fake for #75's sender (sender.Market).
func (m *Market) AsUser() *User {
	return &User{m: m}
}

// LoseNext makes the answer to the next change of kind get lost, as a
// timeout does, whatever the fake answered: the change is session.ErrUnclear.
// delivered says whether it reached the fake first; one that didn't never
// got there, so a FailNext waits for the next change that does. With changes
// of one kind at once, the one that takes it first loses it.
func (m *Market) LoseNext(kind Change, delivered bool) {
	switch kind {
	case ChangeMessage, ChangeBid, ChangeWithdraw:
	default:
		panic(fmt.Sprintf("fakemp: no change %q", kind))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lose == nil {
		m.lose = map[Change]bool{}
	}
	m.lose[kind] = delivered
}

// LoseNext is the Market's LoseNext.
func (u *User) LoseNext(kind Change, delivered bool) { u.m.LoseNext(kind, delivered) }

// FailNextRead makes the next read (the inbox, a chat, the bids) fail with
// err, as Marktplaats answers it: session's errors as they are.
func (m *Market) FailNextRead(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failRead = err
}

// FailNextRead is the Market's FailNextRead.
func (u *User) FailNextRead(err error) { u.m.FailNextRead(err) }

// read gives the error the next read fails with, once; a read whose ctx
// ended fails as the client's does.
func (u *User) read(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("fakemp: %w", err)
	}
	u.m.mu.Lock()
	err := u.m.failRead
	u.m.failRead = nil
	u.m.mu.Unlock()
	if err != nil {
		return asSession(err, false)
	}
	return nil
}

// lost reports whether kind's answer is to be lost, and whether to deliver.
func (u *User) lost(kind Change) (lose, deliver bool) {
	u.m.mu.Lock()
	defer u.m.mu.Unlock()
	deliver, lose = u.m.lose[kind]
	delete(u.m.lose, kind)
	return lose, deliver
}

// change does one change of kind. One whose ctx ended doesn't go out and is
// unclear, as the client's is; a lost answer is unclear whatever happened.
func (u *User) change(ctx context.Context, kind Change, do func() error) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%w: %v", session.ErrUnclear, err)
	}
	lose, deliver := u.lost(kind)
	if !lose {
		return asSession(do(), true)
	}
	if deliver {
		_ = do()
	}
	return fmt.Errorf("%w: %s answer lost", session.ErrUnclear, kind)
}

// sessionErrors are the client's own errors: given to FailNext, they pass
// as they are.
var sessionErrors = []error{session.ErrNeedsLogin, session.ErrBlocked, session.ErrChallenge, session.ErrRateLimited,
	session.ErrRude, session.ErrRefused, session.ErrUnclear, session.ErrUnavailable}

// asSession turns the fake's errors into the client's: a stop for logged
// out or rate limited, refused for what the listing doesn't take, and
// session's own as they are. Anything else is what a broken connection is
// to the client: unclear for a change, a plain error for a read.
func asSession(err error, change bool) error {
	if err == nil {
		return nil
	}
	for _, known := range sessionErrors {
		if errors.Is(err, known) {
			return err
		}
	}
	switch {
	case errors.Is(err, ErrLoggedOut):
		return fmt.Errorf("%w: %v", session.ErrNeedsLogin, err)
	case errors.Is(err, ErrRateLimited):
		return fmt.Errorf("%w: %v", session.ErrRateLimited, err)
	case errors.Is(err, ErrNoBid):
		return fmt.Errorf("%w: %v", session.ErrCantWithdraw, err)
	case errors.Is(err, ErrSold), errors.Is(err, ErrGone), errors.Is(err, ErrReserved), errors.Is(err, ErrBidTooLow),
		errors.Is(err, ErrNoBids), errors.Is(err, ErrNotFound):
		return fmt.Errorf("%w: %v", session.ErrRefused, err)
	case change:
		return fmt.Errorf("%w: %v", session.ErrUnclear, err)
	}
	return fmt.Errorf("fakemp: %w", err)
}

// chatItem is the listing of a chat that exists, else a refusal, as the
// client gets for a chat Marktplaats doesn't know.
func (u *User) chatItem(conversation string) (string, error) {
	item, ok := strings.CutPrefix(conversation, conversationPrefix)
	if ok {
		u.m.mu.Lock()
		ok = false
		for _, msg := range u.m.messages {
			if msg.ItemID == item {
				ok = true
				break
			}
		}
		u.m.mu.Unlock()
	}
	if !ok {
		return "", fmt.Errorf("%w: no chat %q", session.ErrRefused, conversation)
	}
	return item, nil
}

// Conversations lists a chat for every listing with messages, the last
// message of each with it.
func (u *User) Conversations(ctx context.Context) ([]session.Conversation, error) {
	if err := u.read(ctx); err != nil {
		return nil, err
	}
	u.m.mu.Lock()
	defer u.m.mu.Unlock()
	out := []session.Conversation{}
	at := map[string]int{}
	for _, msg := range u.m.messages {
		i, ok := at[msg.ItemID]
		if !ok {
			i = len(out)
			at[msg.ItemID] = i
			out = append(out, session.Conversation{ID: session.ID(conversationPrefix + msg.ItemID), ItemID: msg.ItemID, SellerID: Seller})
		}
		c := &out[i]
		if msg.From == Seller {
			c.Unread++
		}
		c.LastMessage = &struct {
			ID       session.ID `json:"id"`
			SenderID session.ID `json:"senderId"`
			At       time.Time  `json:"receivedDate"`
		}{ID: session.ID(msg.ID), SenderID: session.ID(msg.From), At: msg.At}
	}
	return out, nil
}

// Messages reads a chat, oldest first.
func (u *User) Messages(ctx context.Context, conversation string) ([]session.Message, error) {
	if err := u.read(ctx); err != nil {
		return nil, err
	}
	item, err := u.chatItem(conversation)
	if err != nil {
		return nil, err
	}
	out := []session.Message{}
	for _, msg := range u.m.Messages(item) {
		m := session.Message{ID: session.ID(msg.ID), SenderID: session.ID(msg.From), At: msg.At}
		m.Data.Kind, m.Data.Text = session.TextMessage, msg.Text
		out = append(out, m)
	}
	return out, nil
}

// StartChat starts the listing's chat with the first message.
func (u *User) StartChat(ctx context.Context, itemID, text string) error {
	return u.change(ctx, ChangeMessage, func() error {
		_, err := u.m.Send(itemID, text)
		return err
	})
}

// Send sends a message in a chat that exists and returns its ID.
func (u *User) Send(ctx context.Context, conversation, text string) (string, error) {
	item, err := u.chatItem(conversation)
	if err != nil {
		return "", err
	}
	var id string
	err = u.change(ctx, ChangeMessage, func() error {
		var err error
		id, err = u.m.Send(item, text)
		return err
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// Bids reads the listing's bids not taken back, and the lowest bid it takes
// now: its minimum, or a step above the highest.
func (u *User) Bids(ctx context.Context, itemID string) (session.Bids, error) {
	if err := u.read(ctx); err != nil {
		return session.Bids{}, err
	}
	u.m.mu.Lock()
	defer u.m.mu.Unlock()
	l, ok := u.m.listings[itemID]
	if !ok {
		return session.Bids{}, fmt.Errorf("%w: %v", session.ErrRefused, ErrNotFound)
	}
	out := session.Bids{Bids: []session.Bid{}, MinimumCents: l.MinBidCents}
	if top := u.m.highest(itemID, ""); top > 0 {
		out.MinimumCents = max(out.MinimumCents, top+bidStep)
	}
	for _, b := range u.m.bids {
		if b.ItemID != itemID || b.Withdrawn {
			continue
		}
		sb := session.Bid{ID: session.ID(b.ID), Cents: b.AmountCents, At: b.At}
		sb.User.ID = session.ID(b.By)
		out.Bids = append(out.Bids, sb)
	}
	return out, nil
}

// PlaceBid places a bid; like Marktplaats, its ID isn't given back.
func (u *User) PlaceBid(ctx context.Context, itemID string, cents int64) error {
	return u.change(ctx, ChangeBid, func() error {
		_, err := u.m.PlaceBid(itemID, cents)
		return err
	})
}

// DeleteBid takes one bid of the buyer's back, as Marktplaats' delete-bid
// does. Every refusal is session.ErrCantWithdraw, as the client's is. One
// already taken back is done: the sender's rule (docs/BUYER.md), not a
// recording.
func (u *User) DeleteBid(ctx context.Context, bidID string) error {
	err := u.change(ctx, ChangeWithdraw, func() error { return u.m.withdrawOne(bidID) })
	if errors.Is(err, session.ErrRefused) && !errors.Is(err, session.ErrCantWithdraw) {
		return fmt.Errorf("%w: %v", session.ErrCantWithdraw, err)
	}
	return err
}

// withdrawOne takes the buyer's bid with id back, all under the lock: a
// FailNext first, as on the network, then one already taken back is done,
// also on a listing sold since.
func (m *Market) withdrawOne(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.failNext; err != nil {
		m.failNext = nil
		return err
	}
	for i := range m.bids {
		b := &m.bids[i]
		if b.ID != id || b.By != Us {
			continue
		}
		if b.Withdrawn {
			return nil
		}
		if _, err := m.open(b.ItemID); err != nil {
			return err
		}
		b.Withdrawn = true
		m.receive(Received{ID: m.nextID("withdraw"), ItemID: b.ItemID, Kind: buyer.SendWithdrawBid, At: m.now()})
		return nil
	}
	return ErrNoBid
}
