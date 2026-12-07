// Package fakemp is a fake Marktplaats for the AI buyer's tests (#84): in
// memory, on a clock the test moves, with listings, a chat per listing and
// bids. It does what #75's client will do as the signed-in user (send a
// message, read what is new, place, read and take back bids) and records
// everything it received, which the fake-seller checks read. It talks to
// nothing. Sign-in (#74), ordering (#82) and the HTTP shape of #73's
// recordings (#75) are not here; AsUser is the fake as #75's sender sees it.
package fakemp

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/buyer/agent"
)

// Errors as Marktplaats gives them, in the client's own words.
var (
	ErrSold        = errors.New("the listing is sold")
	ErrGone        = errors.New("the listing is gone")
	ErrReserved    = errors.New("the listing is reserved")
	ErrBidTooLow   = errors.New("the bid is lower than the highest bid or the minimum")
	ErrNoBid       = errors.New("no bid of ours to take back")
	ErrNoBids      = errors.New("this listing takes no bids")
	ErrNotFound    = errors.New("no such listing")
	ErrLoggedOut   = errors.New("logged out")
	ErrRateLimited = errors.New("rate limited")
)

// Who wrote a message or placed a bid.
const (
	Us     = "buyer"
	Seller = "seller"
	Other  = "other"
)

// Listing is a listing on the fake.
type Listing struct {
	ItemID      string
	Title       string
	PriceType   string // FIXED, MIN_BID or FAST_BID
	AskingCents int64
	MinBidCents int64
	Status      agent.ListingStatus
}

// Message is one message in a listing's chat.
type Message struct {
	ID     string
	ItemID string
	From   string
	Text   string
	At     time.Time
}

// Bid is one bid on a listing.
type Bid struct {
	ID          string
	ItemID      string
	By          string
	AmountCents int64
	At          time.Time
	Withdrawn   bool
}

// Received is something the buyer sent that reached the fake.
type Received struct {
	ID          string
	ItemID      string
	Kind        buyer.SendKind
	Text        string
	AmountCents int64
	At          time.Time
}

// Market is the fake. Its methods are safe to call at once.
type Market struct {
	mu       sync.Mutex
	now      func() time.Time
	ids      int
	listings map[string]*Listing
	messages []Message
	bids     []Bid
	received []Received
	failNext error
	// lose and failRead are AsUser's LoseNext and FailNextRead.
	lose     map[Change]bool
	failRead error
	// onReceive is called, unlocked, after each thing received.
	onReceive func(Received)
}

// New returns an empty fake on the clock now.
func New(now func() time.Time) *Market {
	return &Market{now: now, listings: map[string]*Listing{}}
}

// OnReceive sets what is called after the fake received something: the
// seller's script.
func (m *Market) OnReceive(f func(Received)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onReceive = f
}

func (m *Market) nextID(prefix string) string {
	m.ids++
	return fmt.Sprintf("%s-%d", prefix, m.ids)
}

// AddListing puts a listing on the fake, open.
func (m *Market) AddListing(l Listing) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l.Status == "" {
		l.Status = agent.ListingOpen
	}
	m.listings[l.ItemID] = &l
}

// FailNext makes the next action of the buyer fail with err (logged out,
// rate limited, …), without it reaching the seller.
func (m *Market) FailNext(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failNext = err
}

// open returns the listing, and an error when it can't take a message or bid.
func (m *Market) open(itemID string) (*Listing, error) {
	if err := m.failNext; err != nil {
		m.failNext = nil
		return nil, err
	}
	l, ok := m.listings[itemID]
	switch {
	case !ok:
		return nil, ErrNotFound
	case l.Status == agent.ListingSold:
		return l, ErrSold
	case l.Status == agent.ListingGone:
		return l, ErrGone
	}
	return l, nil
}

// receive records r and calls the seller's script.
func (m *Market) receive(r Received) {
	m.received = append(m.received, r)
	f := m.onReceive
	if f == nil {
		return
	}
	// Locked again also when the script panics or ends the test, for the
	// caller's deferred unlock.
	m.mu.Unlock()
	defer m.mu.Lock()
	f(r)
}

// Send sends the buyer's message in the listing's chat and returns its ID.
// The first message starts the chat.
func (m *Market) Send(itemID, text string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.open(itemID); err != nil {
		return "", err
	}
	msg := Message{ID: m.nextID("msg"), ItemID: itemID, From: Us, Text: text, At: m.now()}
	m.messages = append(m.messages, msg)
	m.receive(Received{ID: msg.ID, ItemID: itemID, Kind: buyer.SendMessage, Text: text, At: msg.At})
	return msg.ID, nil
}

// PlaceBid places the buyer's bid and returns its ID.
func (m *Market) PlaceBid(itemID string, cents int64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.open(itemID)
	if err != nil {
		return "", err
	}
	if l.Status == agent.ListingReserved {
		return "", ErrReserved
	}
	if l.PriceType != "MIN_BID" && l.PriceType != "FAST_BID" {
		return "", ErrNoBids
	}
	if cents < l.MinBidCents || cents <= m.highest(itemID, "") {
		return "", ErrBidTooLow
	}
	b := Bid{ID: m.nextID("bid"), ItemID: itemID, By: Us, AmountCents: cents, At: m.now()}
	m.bids = append(m.bids, b)
	m.receive(Received{ID: b.ID, ItemID: itemID, Kind: buyer.SendBid, AmountCents: cents, At: b.At})
	return b.ID, nil
}

// WithdrawBid takes the buyer's open bids on the listing back.
func (m *Market) WithdrawBid(itemID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.open(itemID); err != nil {
		return "", err
	}
	found := false
	for i := range m.bids {
		if b := &m.bids[i]; b.ItemID == itemID && b.By == Us && !b.Withdrawn {
			b.Withdrawn, found = true, true
		}
	}
	if !found {
		return "", ErrNoBid
	}
	id := m.nextID("withdraw")
	m.receive(Received{ID: id, ItemID: itemID, Kind: buyer.SendWithdrawBid, At: m.now()})
	return id, nil
}

// highest is the highest bid not withdrawn, of by alone when by isn't "".
func (m *Market) highest(itemID, by string) int64 {
	var top int64
	for _, b := range m.bids {
		if b.ItemID == itemID && !b.Withdrawn && (by == "" || b.By == by) && b.AmountCents > top {
			top = b.AmountCents
		}
	}
	return top
}

// SellerWrites adds the seller's message to the listing's chat.
func (m *Market) SellerWrites(itemID, text string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg := Message{ID: m.nextID("msg"), ItemID: itemID, From: Seller, Text: text, At: m.now()}
	m.messages = append(m.messages, msg)
	return msg.ID
}

// OtherBids places another buyer's bid.
func (m *Market) OtherBids(itemID string, cents int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bids = append(m.bids, Bid{ID: m.nextID("bid"), ItemID: itemID, By: Other, AmountCents: cents, At: m.now()})
}

// SetStatus marks the listing reserved, sold, gone or open again.
func (m *Market) SetStatus(itemID string, status agent.ListingStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l, ok := m.listings[itemID]; ok {
		l.Status = status
	}
}

// NewMessages returns the seller's messages after the first after of all
// messages, and the cursor to read on from: the inbox, as #75 reads it.
func (m *Market) NewMessages(after int) ([]Message, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, msg := range m.messages[min(after, len(m.messages)):] {
		if msg.From == Seller {
			out = append(out, msg)
		}
	}
	return out, len(m.messages)
}

// Listing is the listing as the buyer sees it now.
func (m *Market) Listing(itemID string) (agent.Listing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.listings[itemID]
	if !ok {
		return agent.Listing{}, ErrNotFound
	}
	asking := l.AskingCents
	out := agent.Listing{Status: l.Status, PriceType: l.PriceType, AskingCents: &asking,
		HighestBidCents: m.highest(itemID, ""), OurBidCents: m.highest(itemID, Us)}
	for _, b := range m.bids {
		if b.ItemID == itemID && !b.Withdrawn {
			out.Bids++
		}
	}
	return out, nil
}

// Received returns everything the buyer sent that reached the fake, in order.
func (m *Market) Received() []Received {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Received(nil), m.received...)
}

// Messages returns the whole chat of a listing, in order.
func (m *Market) Messages(itemID string) []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, msg := range m.messages {
		if msg.ItemID == itemID {
			out = append(out, msg)
		}
	}
	return out
}
