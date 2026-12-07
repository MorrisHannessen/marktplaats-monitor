package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

// alertOn records item for the watch s is for, from seller 7, and returns
// its alert's ID.
func alertOn(t *testing.T, s *Store, item string, now time.Time) string {
	t.Helper()
	c := manualTestConfig()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	p := sample(item, 20000)
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	mustRecord(t, s, []marktplaats.Product{p}, c, now)
	var id string
	if err := s.DB.QueryRow(t.Context(), `SELECT id FROM alerts WHERE watch_id = $1 AND item_id = $2`, s.WatchID, item).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// onSale records item for the watch s is for, as a listing on sale now,
// and turns the product's Koopregels on: a yes is checked against both
// (#132).
func onSale(t *testing.T, s *Store, watch, owner, item string, now time.Time) {
	t.Helper()
	mustRecord(t, s, []marktplaats.Product{sample(item, 30000)}, manualTestConfig(), now)
	rulesOn(t, s, watch, owner)
}

// rulesOn turns the watch's Koopregels on ("ask me everything").
func rulesOn(t *testing.T, s *Store, watch, owner string) {
	t.Helper()
	view, err := s.BuyRules(t.Context(), watch, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(t.Context(), watch, owner, askRules(), view.Revision); err != nil {
		t.Fatal(err)
	}
}

// #79: Laat de AI bieden starts a dry run on the alert's listing, for the
// alert's own account only, from its linked chat, once.
func TestStartDryRunFromAlert(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	alert := alertOn(t, s, "m79", now)
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Sam', now())`, admin)

	if offers, err := s.OffersDryRun(ctx); err != nil || offers {
		t.Fatalf("Koopregels off, offered: %t %v", offers, err)
	}
	if _, _, err := s.StartDryRunFromAlert(ctx, admin, alert, 555, 400, now); !errors.Is(err, ErrBuyerRulesOff) {
		t.Fatalf("Koopregels off: %v", err)
	}
	rulesOn(t, s, watch, admin)
	if offers, err := s.OffersDryRun(ctx); err != nil || !offers {
		t.Fatalf("Koopregels on, not offered: %t %v", offers, err)
	}

	// Someone else's alert, a made-up one, another chat: nothing is read.
	other := newAccount(t, s, "ander@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, other)
	for name, err := range map[string]error{
		"someone else's alert": second(s.StartDryRunFromAlert(ctx, other, alert, 0, 0, now)),
		"not an alert":         second(s.StartDryRunFromAlert(ctx, admin, "nope", 555, 0, now)),
		"an unknown alert":     second(s.StartDryRunFromAlert(ctx, admin, "01a1f0cb-7236-7154-b03e-248d111c3b7b", 555, 0, now)),
	} {
		if !errors.Is(err, ErrListingGone) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := s.StartDryRunFromAlert(ctx, admin, alert, 777, 0, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("a chat that isn't the account's: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiations`); n != 0 {
		t.Fatalf("%d negotiations after refused starts", n)
	}

	// The asking price is this watch's, as its alert showed it, not the
	// listing document's.
	execSQL(t, s, `UPDATE watch_listings SET price_cents = 19500 WHERE watch_id = $1 AND item_id = 'm79'`, watch)
	id, created, err := s.StartDryRunFromAlert(ctx, admin, alert, 555, 400, now)
	if err != nil || !created {
		t.Fatalf("start: %v %t", err, created)
	}
	var dry bool
	var seller, asking *int64
	var title string
	if err := s.DB.QueryRow(ctx, `SELECT dry_run, seller_id, title, asking_cents FROM negotiations WHERE id = $1`, id).Scan(&dry, &seller, &title, &asking); err != nil ||
		!dry || seller == nil || *seller != 7 || title != "PS5 disc console" || asking == nil || *asking != 19500 {
		t.Fatalf("negotiation: dry %t seller %v title %q asking %v %v", dry, seller, title, asking, err)
	}
	// The update is confirmed with the start: read again, it starts nothing.
	if state, err := s.Queries.TelegramUpdateState(ctx); err != nil || state.TelegramUpdateOffset != 401 {
		t.Fatalf("offset %d, %v", state.TelegramUpdateOffset, err)
	}
	again, created, err := s.StartDryRunFromAlert(ctx, admin, alert, 555, 401, now)
	if err != nil || created || again != id {
		t.Fatalf("a second press: %s %t %v", again, created, err)
	}

	// A skipped seller's listing, and a listing that is gone.
	skipped := alertOn(t, s, "m80", now)
	if err := s.Queries.SkipSeller(ctx, db.SkipSellerParams{SellerID: 7, AddedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.StartDryRunFromAlert(ctx, admin, skipped, 555, 0, now); !errors.Is(err, ErrNegotiationSeller) {
		t.Fatalf("a skipped seller: %v", err)
	}
	execSQL(t, s, `DELETE FROM watch_listings WHERE watch_id = $1 AND item_id = 'm80'`, watch)
	if _, _, err := s.StartDryRunFromAlert(ctx, admin, skipped, 555, 0, now); !errors.Is(err, ErrListingGone) {
		t.Fatalf("a pruned listing: %v", err)
	}
	// An archived product's alerts start nothing.
	execSQL(t, s, `UPDATE watches SET archived_at = now() WHERE id = $1`, watch)
	if _, _, err := s.StartDryRunFromAlert(ctx, admin, alert, 555, 0, now); !errors.Is(err, ErrListingGone) {
		t.Fatalf("an archived product: %v", err)
	}
	if offers, err := s.OffersDryRun(ctx); err != nil || offers {
		t.Fatalf("an archived product, offered: %t %v", offers, err)
	}
}

func second[A, B any](_ A, _ B, err error) error { return err }

// A dry run that waits on the user, with a question that still asks or
// paused, or on a wake to come, isn't stopped as idle (#79).
func TestIdleDryRunWaitingOnTheUser(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	rulesOn(t, s, watch, admin)
	start := func(item string) string {
		alertOn(t, s, item, now)
		id, _, err := s.StartDryRun(ctx, admin, watch, item, 0, 0, now)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	asking := start("m91")
	dueOnly(t, s, asking, now)
	c := mustClaim(t, s, "agent", now)
	if _, err := s.Ask(ctx, c.ID, c.ClaimID, buyer.Question{Kind: buyer.AboutUnclear, Note: "Wat bedoelt hij?",
		Step: buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 15000}}, SeenSeq: c.EventSeq}, ExpiresAt: now.Add(48 * time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseNegotiation(ctx, c.ID, c.ClaimID, nil, now); err != nil {
		t.Fatal(err)
	}
	paused := start("m92")
	if err := s.PauseNegotiation(ctx, admin, paused, now); err != nil {
		t.Fatal(err)
	}
	waking := start("m93")
	execSQL(t, s, `UPDATE negotiations SET wake_at = $2 WHERE id = $1`, waking, now.Add(3*DryRunIdle))
	idle := start("m94")
	execSQL(t, s, `UPDATE negotiations SET wake_at = NULL WHERE id = $1`, idle)

	pruned, err := s.PruneNegotiations(ctx, now.Add(DryRunIdle+time.Hour))
	if err != nil || pruned.Stopped != 1 {
		t.Fatalf("pruned %+v %v", pruned, err)
	}
	for name, id := range map[string]string{"a question that asks": asking, "paused": paused, "a wake to come": waking} {
		if state := negotiationState(t, s, id); state == string(buyer.Stopped) {
			t.Errorf("%s: stopped", name)
		}
	}
	if state := negotiationState(t, s, idle); state != string(buyer.Stopped) {
		t.Fatalf("an idle one: %s", state)
	}
	// Once the question expired (an event), it is idle a day later.
	execSQL(t, s, `UPDATE approvals SET expires_at = $2 WHERE negotiation_id = $1`, asking, now.Add(DryRunIdle+2*time.Hour))
	for _, at := range []time.Time{now.Add(DryRunIdle + 3*time.Hour), now.Add(2*DryRunIdle + 4*time.Hour)} {
		if _, err := s.PruneNegotiations(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	if state := negotiationState(t, s, asking); state != string(buyer.Stopped) {
		t.Fatalf("after the question expired: %s", state)
	}
}

// The rules and the listing are read again in the start's transaction: a
// change made after the first read counts (#79).
func TestDryRunStartReadsTheProductAgain(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	alertOn(t, s, "m95", now)
	rulesOn(t, s, watch, admin)
	view, err := s.BuyRules(ctx, watch, admin)
	if err != nil {
		t.Fatal(err)
	}
	in := NewNegotiation{Account: admin, WatchID: watch, ItemID: "m95", Title: "PS5", URL: "https://www.marktplaats.nl/v/m95",
		Rules: view.Rules, DryRun: true, FromProduct: true}
	// Turned off after the read.
	execSQL(t, s, `UPDATE watches SET buy_rules = '{"version": 1, "mode": "off"}' WHERE id = $1`, watch)
	if _, _, err := s.StartNegotiation(ctx, in, now); !errors.Is(err, ErrBuyerRulesOff) {
		t.Fatalf("rules turned off: %v", err)
	}
	rulesOn(t, s, watch, admin)
	// Pruned after the read.
	execSQL(t, s, `DELETE FROM watch_listings WHERE watch_id = $1 AND item_id = 'm95'`, watch)
	if _, _, err := s.StartNegotiation(ctx, in, now); !errors.Is(err, ErrListingGone) {
		t.Fatalf("listing pruned: %v", err)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiations`); n != 0 {
		t.Fatalf("%d started", n)
	}
}

// A dry run nothing happens in is stopped after DryRunIdle, so the listing
// can have a new one; a real negotiation isn't.
func TestIdleDryRunStops(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	alertOn(t, s, "m81", now)
	rulesOn(t, s, watch, admin)
	dry, _, err := s.StartDryRun(ctx, admin, watch, "m81", 0, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	real := startNegotiation(t, s, newNegotiation(admin, watch, "m82"), now)
	if _, err := s.PruneNegotiations(ctx, now.Add(DryRunIdle-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if state := negotiationState(t, s, dry); state != string(buyer.Found) {
		t.Fatalf("stopped too soon: %s", state)
	}
	pruned, err := s.PruneNegotiations(ctx, now.Add(DryRunIdle+time.Minute))
	if err != nil || pruned.Stopped != 1 {
		t.Fatalf("pruned %+v %v", pruned, err)
	}
	if state := negotiationState(t, s, dry); state != string(buyer.Stopped) {
		t.Fatalf("a dry run after a day: %s", state)
	}
	if n := countRows(t, s, `SELECT count(*) FROM negotiation_events WHERE negotiation_id = $1 AND reason = $2`, dry, ReasonDryRunIdle); n != 1 {
		t.Fatal("no dry_run_idle event")
	}
	if state := negotiationState(t, s, real); state != string(buyer.Found) {
		t.Fatalf("a real one stopped: %s", state)
	}
	next, created, err := s.StartDryRun(ctx, admin, watch, "m81", 0, 0, now.Add(DryRunIdle+time.Hour))
	if err != nil || !created || next == dry {
		t.Fatalf("a new dry run after the stop: %s %t %v", next, created, err)
	}
}
