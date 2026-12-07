package sender

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/store"
)

// Reader reads the inbox of every account with open negotiations, for the
// sellers' new messages, and watches the account's bids. An account is read
// every Busy while something new comes in, slower up to Quiet when nothing
// does, and backs off up to Backoff on errors. A stopped session isn't read.
type Reader struct {
	Store   Store
	Markets func(ctx context.Context, account string) (Market, error)
	// Busy, Quiet and Backoff are the waits between an account's reads; Tick
	// is how often the reader looks which account is due.
	Busy, Quiet, Backoff, Tick time.Duration
	// Parallel accounts are read at once, each for at most AccountLimit; the
	// chats read longest ago come first, so a cut-off one is first next time.
	Parallel     int
	AccountLimit time.Duration
	// BidsEvery is how often a listing's bids are read.
	BidsEvery time.Duration
	Now       func() time.Time

	mu   sync.Mutex
	next map[string]time.Time
	wait map[string]time.Duration
	// seen is each chat's last message read, bids each listing's last state,
	// bidsAt when it was read, readAt when each negotiation's chat was.
	seen   map[string]session.ID
	bids   map[string]string
	bidsAt map[string]time.Time
	readAt map[string]time.Time
	// missing is the negotiations whose chat wasn't in the inbox, logged once.
	missing map[string]bool
}

// ReaderDefaults are #73's starting numbers: the inbox no more often than
// every 30 s, which is what the site does in the background.
func ReaderDefaults(r *Reader) {
	r.Busy, r.Quiet, r.Backoff, r.Tick = 30*time.Second, 10*time.Minute, 30*time.Minute, 10*time.Second
	r.Parallel, r.AccountLimit, r.BidsEvery = 4, 5*time.Minute, 10*time.Minute
}

func (r *Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run reads until ctx ends.
func (r *Reader) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := r.Round(ctx); err != nil && ctx.Err() == nil {
			slog.Error("buyer inbox", "error", err)
		}
		if Sleep(ctx, r.Tick) != nil {
			return
		}
	}
}

// Round reads every account that is due, Parallel at a time. One account's
// failure is that account's: the others are read.
func (r *Reader) Round(ctx context.Context) error {
	chats, err := r.Store.ChatsToRead(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.next == nil {
		r.next, r.wait, r.seen, r.bids, r.missing = map[string]time.Time{}, map[string]time.Duration{}, map[string]session.ID{}, map[string]string{}, map[string]bool{}
		r.bidsAt, r.readAt = map[string]time.Time{}, map[string]time.Time{}
	}
	r.mu.Unlock()
	byAccount := map[string][]store.ChatToRead{}
	order := []string{}
	for _, c := range chats {
		if _, ok := byAccount[c.Account]; !ok {
			order = append(order, c.Account)
		}
		byAccount[c.Account] = append(byAccount[c.Account], c)
	}
	slots := make(chan struct{}, max(r.Parallel, 1))
	var wg sync.WaitGroup
	for _, account := range order {
		r.mu.Lock()
		due := !r.now().Before(r.next[account])
		r.mu.Unlock()
		if !due {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-slots }()
			r.account(ctx, account, byAccount[account])
		})
	}
	wg.Wait()
	return nil
}

// account reads one account and sets when it is due again.
func (r *Reader) account(ctx context.Context, account string, chats []store.ChatToRead) {
	actx, cancel := ctx, context.CancelFunc(func() {})
	if r.AccountLimit > 0 {
		actx, cancel = context.WithTimeout(ctx, r.AccountLimit)
	}
	news, err := r.readAccount(actx, account, chats)
	cancel()
	r.mu.Lock()
	wait := r.wait[account]
	switch {
	case err != nil:
		wait = min(max(2*wait, r.Busy), r.Backoff)
	case news:
		wait = r.Busy
	default:
		wait = min(max(2*wait, r.Busy), r.Quiet)
	}
	r.wait[account], r.next[account] = wait, r.now().Add(wait)
	r.mu.Unlock()
	if err == nil {
		readsTotal.add("ok")
		return
	}
	readsTotal.add("failed")
	if status, stop := session.Stops(err); stop {
		if _, serr := r.Store.SetSessionStatus(ctx, account, chats[0].SessionVersion, status, "", r.now()); serr != nil && !errors.Is(serr, store.ErrSessionChanged) {
			slog.Error("buyer inbox: the session's stop wasn't written", "account", account, "error", serr)
		}
		return
	}
	slog.Warn("buyer inbox: reading failed", "account", account, "error", err)
}

// readAccount reads one account's chats and bids; news is true when a
// seller's message came in.
func (r *Reader) readAccount(ctx context.Context, account string, chats []store.ChatToRead) (news bool, err error) {
	m, err := r.Markets(ctx, account)
	if err != nil {
		return false, err
	}
	convs, err := m.Conversations(ctx)
	if err != nil {
		return false, err
	}
	byID, byItem := map[string]session.Conversation{}, map[string]session.Conversation{}
	for _, c := range convs {
		byID[string(c.ID)], byItem[c.ItemID] = c, c
	}
	r.mu.Lock()
	chats = slices.Clone(chats)
	slices.SortStableFunc(chats, func(a, b store.ChatToRead) int { return r.readAt[a.NegotiationID].Compare(r.readAt[b.NegotiationID]) })
	r.mu.Unlock()
	for _, chat := range chats {
		if ctx.Err() != nil {
			// The account's time is up; the rest come first next time.
			return news, nil
		}
		c, ok := byID[chat.ConversationID]
		if !ok {
			if c, ok = byItem[chat.ItemID]; !ok {
				r.mu.Lock()
				first := !r.missing[chat.NegotiationID]
				r.missing[chat.NegotiationID] = true
				r.mu.Unlock()
				if first {
					slog.Info("buyer inbox: a negotiation's chat isn't in the inbox", "negotiation", chat.NegotiationID)
				}
				continue
			}
			if err := r.Store.SetConversation(ctx, account, chat.NegotiationID, string(c.ID)); err != nil {
				if !skip(ctx, chat, err) {
					return news, err
				}
				continue
			}
		}
		got, err := r.readChat(ctx, m, chat, c)
		if err != nil && !skip(ctx, chat, err) {
			return news, err
		}
		r.mu.Lock()
		r.readAt[chat.NegotiationID] = r.now()
		r.mu.Unlock()
		news = news || got
		if chat.HasBid && chat.OwnUserID != "" && r.bidsDue(chat.NegotiationID) {
			if err := r.watchBids(ctx, m, chat); err != nil && !skip(ctx, chat, err) {
				return news, err
			}
		}
	}
	return news, nil
}

// bidsDue reports whether a negotiation's bids are due a read, and if so
// marks them read now.
func (r *Reader) bidsDue(negotiation string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if at, ok := r.bidsAt[negotiation]; ok && r.now().Before(at.Add(r.BidsEvery)) {
		return false
	}
	r.bidsAt[negotiation] = r.now()
	return true
}

// skip reports whether one chat's error is that chat's only: logged and
// skipped, so the account's other chats are read. A stop isn't.
func skip(ctx context.Context, chat store.ChatToRead, err error) bool {
	if _, stop := session.Stops(err); stop || ctx.Err() != nil {
		return false
	}
	readsTotal.add("chat_failed")
	slog.Warn("buyer inbox: a chat wasn't read", "negotiation", chat.NegotiationID, "error", err)
	return true
}

// readChat records the seller's new text messages of one chat, oldest
// first, and none from before the negotiation started. A chat whose last
// message was read already isn't read again.
func (r *Reader) readChat(ctx context.Context, m Market, chat store.ChatToRead, c session.Conversation) (bool, error) {
	last := session.ID("")
	if c.LastMessage != nil {
		last = c.LastMessage.ID
	}
	r.mu.Lock()
	seen := r.seen[string(c.ID)]
	r.mu.Unlock()
	// The client never marks a chat read, so the unread count stays up.
	if last != "" && last == seen {
		return false, nil
	}
	messages, err := m.Messages(ctx, string(c.ID))
	if err != nil {
		return false, err
	}
	messages = slices.Clone(messages)
	slices.SortStableFunc(messages, func(a, b session.Message) int { return a.At.Compare(b.At) })
	news, hasLast := false, false
	for _, msg := range messages {
		hasLast = hasLast || msg.ID == last
		if !fromSeller(msg, c, chat.OwnUserID) || msg.Data.Kind != session.TextMessage || strings.TrimSpace(msg.Data.Text) == "" || msg.ID == "" {
			continue
		}
		if !chat.Since.IsZero() && msg.At.Before(chat.Since) {
			// From before the negotiation: an earlier chat about the listing.
			continue
		}
		text := msg.Data.Text
		if len(text) > store.MaxIncomingText {
			text = truncate(text, store.MaxIncomingText)
		}
		added, err := r.Store.RecordIncoming(ctx, chat.NegotiationID, store.Incoming{Kind: buyer.SendMessage, Text: text, ExternalID: string(msg.ID)}, r.now())
		if errors.Is(err, buyer.ErrInvalidStep) {
			// A message the store can't take (odd characters, ...) is skipped,
			// not a reason to back off.
			slog.Warn("buyer inbox: a seller's message was skipped", "negotiation", chat.NegotiationID, "error", err)
			continue
		}
		if err != nil {
			return news, err
		}
		news = news || added
	}
	// Only once the chat itself shows the last message: until then it is
	// read again.
	if hasLast {
		r.mu.Lock()
		r.seen[string(c.ID)] = last
		r.mu.Unlock()
	}
	return news, nil
}

// fromSeller: the chat's seller wrote it; not the account, not Marktplaats.
// Without the seller's ID only the account's own tells them apart; without
// either nothing is passed on.
func fromSeller(msg session.Message, c session.Conversation, own string) bool {
	switch {
	case msg.SenderID == session.SystemSender:
		return false
	case c.SellerID != "":
		return msg.SenderID == c.SellerID && string(msg.SenderID) != own
	}
	return own != "" && string(msg.SenderID) != own
}

// watchBids keeps the bids on a listing for the agent (#133), and counts the
// changes to the account's bid: outbid, or gone.
func (r *Reader) watchBids(ctx context.Context, m Market, chat store.ChatToRead) error {
	bids, err := m.Bids(ctx, chat.ItemID)
	if err != nil {
		return err
	}
	state, top := "gone", int64(0)
	var mine int64
	for _, b := range bids.Bids {
		top = max(top, b.Cents)
		if string(b.User.ID) == chat.OwnUserID {
			mine = max(mine, b.Cents)
		}
	}
	switch {
	case mine > 0 && mine >= top:
		state = "highest"
	case mine > 0:
		state = "outbid"
	}
	r.mu.Lock()
	before, known := r.bids[chat.NegotiationID]
	r.bids[chat.NegotiationID] = state
	r.mu.Unlock()
	if known && before != state && state != "highest" {
		bidChangesTotal.add(state)
	}
	return r.Store.RecordListingBids(ctx, chat.NegotiationID, store.ListingBids{HighestCents: top, OursCents: mine, Bids: len(bids.Bids)}, r.now())
}

func truncate(s string, n int) string { return strings.ToValidUTF8(s[:n], "") }
