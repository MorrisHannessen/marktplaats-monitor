package monitor

import (
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

// step claims negotiation id and applies step at the chat's clock.
func (c *buyerChat) step(id string, step buyer.Step) {
	c.t.Helper()
	ctx := c.t.Context()
	execSQL(c.t, c.s, `UPDATE negotiations SET wake_at = CASE WHEN id = $1 THEN $2::timestamptz END WHERE finished_at IS NULL`, id, *c.clock)
	claim, err := c.s.ClaimNegotiation(ctx, "agent", *c.clock, time.Hour)
	if err != nil || claim.ID != id {
		c.t.Fatalf("claim %+v %v", claim, err)
	}
	step.SeenSeq = claim.EventSeq
	if err := c.s.ApplyStep(ctx, id, claim.ClaimID, step, nil, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	if err := c.s.ReleaseNegotiation(ctx, id, claim.ClaimID, nil, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	c.sent()
}

// sent finishes the pending actions as sent.
func (c *buyerChat) sent() {
	c.t.Helper()
	for {
		a, err := c.s.ClaimAction(c.t.Context(), "sender", *c.clock, time.Minute)
		if err != nil {
			return
		}
		if err := c.s.FinishAction(c.t.Context(), a.ID, a.ClaimID, store.ActionResult{Sent: true}, *c.clock); err != nil {
			c.t.Fatal(err)
		}
	}
}

// agreed starts a negotiation on item and agrees €250 with the seller.
func (c *buyerChat) agreed(item string) string {
	c.t.Helper()
	ctx := c.t.Context()
	rules := config.DefaultBuyRules()
	rules.Mode = config.BuyModeAuto
	rules.Price.MaxCents = ptr(int64(30000))
	rules.Pickup.Allowed = true
	c.listed(item, rules)
	id, _, err := c.s.StartNegotiation(ctx, store.NewNegotiation{Account: c.admin, WatchID: c.watch, ItemID: item, Title: "PS5 Slim",
		URL: "https://www.marktplaats.nl/v/" + item, AskingCents: ptr(int64(30000)), PriceType: "FIXED", Rules: rules}, *c.clock)
	if err != nil {
		c.t.Fatal(err)
	}
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi"}}})
	if _, err := c.s.RecordIncoming(ctx, id, store.Incoming{Kind: buyer.SendMessage, Text: "250 is goed", ExternalID: "in-" + item}, *c.clock); err != nil {
		c.t.Fatal(err)
	}
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Deal"}}, To: buyer.Agreed, AgreedCents: 25000})
	return id
}

func pickupAt(at time.Time) *buyer.Pickup {
	return &buyer.Pickup{At: at, Place: "Dorpsstraat 1 & 2, Utrecht", SellerName: "Jan <b>"}
}

func TestPickupInTelegram(t *testing.T) {
	c := newBuyerChat(t)
	id := c.agreed("m1")
	at := c.clock.Add(26 * time.Hour)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot morgen"}}, To: buyer.PickupPlanned, Pickup: pickupAt(at)})
	c.send()
	notice := c.bot.last()
	if !strings.Contains(notice.Text, "Ophalen") || !strings.Contains(notice.Text, "Dorpsstraat 1 &amp; 2, Utrecht") ||
		!strings.Contains(notice.Text, `href="https://www.google.com/maps/search/?api=1&amp;query=Dorpsstraat+1+%26+2%2C+Utrecht"`) ||
		!strings.Contains(notice.Text, "bij Jan &lt;b&gt;") || len(notice.Buttons) != 0 {
		t.Fatalf("the pickup's notice: %+v", notice)
	}
	var status *tgMessage
	for _, m := range c.bot.sentTo("555") {
		if m.ID != notice.ID && strings.Contains(m.Text, "Ophalen: ") {
			status = &m
		}
	}
	if status == nil {
		t.Fatalf("the status message doesn't show the pickup: %+v", c.bot.sentTo("555"))
	}
	// Two hours before: the reminder, with Lukt and Lukt niet.
	*c.clock = at.Add(-buyer.PickupReminderBefore)
	c.send()
	reminder := c.bot.last()
	if !strings.Contains(reminder.Text, "Lukt het?") || len(reminder.Buttons) != 1 || len(reminder.Buttons[0]) != 2 {
		t.Fatalf("the reminder: %+v", reminder)
	}
	if toast := c.press(reminder.ID, reminder.Buttons[0][0].Data); toast != "Fijn, tot straks" {
		t.Fatalf("Lukt: %q", toast)
	}
	if toast := c.press(reminder.ID, reminder.Buttons[0][1].Data); toast != "De AI plant een nieuwe afspraak" {
		t.Fatalf("Lukt niet: %q", toast)
	}
	var planned *time.Time
	if err := c.s.DB.QueryRow(t.Context(), `SELECT pickup_at FROM negotiations WHERE id = $1`, id).Scan(&planned); err != nil || planned != nil {
		t.Fatalf("the pickup stays: %v %v", planned, err)
	}
	// Planned again: the old reminder's buttons no longer count.
	again := c.clock.Add(5 * time.Hour)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Later dan"}}, Pickup: pickupAt(again)})
	if toast := c.press(reminder.ID, reminder.Buttons[0][1].Data); toast != "Deze afspraak geldt niet meer" {
		t.Fatalf("an old Lukt niet: %q", toast)
	}
	// Two hours after: "Gelukt?", and Gelukt ends it.
	*c.clock = again.Add(buyer.PickupCheckAfter)
	c.send()
	check := c.bot.last()
	if !strings.Contains(check.Text, "Is het ophalen gelukt?") || len(check.Buttons) != 1 {
		t.Fatalf("Gelukt?: %+v", check)
	}
	if toast := c.press(check.ID, check.Buttons[0][0].Data); toast != "Afgerond" {
		t.Fatalf("Gelukt: %q", toast)
	}
	var state string
	if err := c.s.DB.QueryRow(t.Context(), `SELECT state FROM negotiations WHERE id = $1`, id).Scan(&state); err != nil || state != string(buyer.Done) {
		t.Fatalf("state %q %v", state, err)
	}
	// Another chat's press doesn't count.
	other := c.agreed("m2")
	c.step(other, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Ok"}}, To: buyer.PickupPlanned, Pickup: pickupAt(c.clock.Add(3 * time.Hour))})
	c.next++
	c.poll(pressUpdate(c.next, 777, 777, 1, "pk:"+other+":1:c"))
	if err := c.s.DB.QueryRow(t.Context(), `SELECT pickup_at FROM negotiations WHERE id = $1`, other).Scan(&planned); err != nil || planned == nil {
		t.Fatalf("a stranger dropped the pickup: %v", err)
	}
}

// #14 of the final review: a reminder not sent yet when the pickup moved
// isn't sent: it would show the new pickup under the old one's buttons.
func TestStaleReminderNotSent(t *testing.T) {
	c := newBuyerChat(t)
	id := c.agreed("m1")
	at := c.clock.Add(26 * time.Hour)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot morgen"}}, To: buyer.PickupPlanned, Pickup: pickupAt(at)})
	c.send()
	*c.clock = at.Add(-buyer.PickupReminderBefore)
	if n, err := c.s.PickupMessages(t.Context(), *c.clock); err != nil || n != 1 {
		t.Fatalf("reminder: %d %v", n, err)
	}
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Morgen dan"}}, Pickup: pickupAt(at.Add(24 * time.Hour))})
	c.send()
	for _, m := range c.bot.sentTo("555") {
		// The status message lists it; a notice of its own has its buttons.
		if strings.Contains(m.Text, "Lukt het?") && len(m.Buttons) > 0 {
			t.Fatalf("the old reminder went: %+v", m)
		}
	}
}

// #101: once the pickup's place and the seller's name are blanked, the
// Telegram messages that showed them follow: the pickup's notice turns
// neutral, and the status message is drawn again without them, also for an
// account that can no longer use the buyer.
func TestPickupPlaceLeavesTelegram(t *testing.T) {
	for _, demoted := range []bool{false, true} {
		t.Run(map[bool]string{false: "admin", true: "demoted"}[demoted], func(t *testing.T) { pickupPlaceLeavesTelegram(t, demoted) })
	}
}

func pickupPlaceLeavesTelegram(t *testing.T, demoted bool) {
	c := newBuyerChat(t)
	id := c.agreed("m1")
	at := c.clock.Add(26 * time.Hour)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot morgen"}}, To: buyer.PickupPlanned, Pickup: pickupAt(at)})
	c.send()
	notice := *c.bot.last()
	var status tgMessage
	for _, m := range c.bot.sentTo("555") {
		if m.ID != notice.ID && strings.Contains(m.Text, "Ophalen: ") {
			status = m
		}
	}
	if !strings.Contains(notice.Text, "Dorpsstraat") || !strings.Contains(status.Text, "Dorpsstraat") {
		t.Fatalf("the pickup isn't shown: %q / %q", notice.Text, status.Text)
	}
	if demoted {
		execSQL(t, c.s, `UPDATE users SET role = 'user' WHERE id = $1`, c.admin)
	}
	*c.clock = at.Add(buyer.PickupPlaceRetention + time.Hour)
	if _, err := c.s.PruneNegotiations(t.Context(), *c.clock); err != nil {
		t.Fatal(err)
	}
	// A write that draws nothing (a refused edit, a quiet round) doesn't end
	// the redraw.
	execSQL(t, c.s, `UPDATE telegram_buyer_messages SET updated_at = $1 WHERE message_id = $2`, *c.clock, status.ID)
	c.send()
	if got := c.bot.message(notice.ID); strings.Contains(got.Text, "Dorpsstraat") || !strings.Contains(got.Text, neutralText) {
		t.Fatalf("the pickup's notice after the blanking: %q", got.Text)
	}
	if got := c.bot.message(status.ID); strings.Contains(got.Text, "Dorpsstraat") || strings.Contains(got.Text, "Jan") || !strings.Contains(got.Text, "Ophalen: ") {
		t.Fatalf("the status message after the blanking: %q", got.Text)
	}
	// Drawn once: the next round leaves it be.
	edits := c.bot.edits
	c.send()
	if c.bot.edits != edits {
		t.Fatalf("%d more edits", c.bot.edits-edits)
	}
}

// #101: a question that held a pickup turns neutral once the place is
// blanked; one whose pickup is still to come stays.
func TestPickupQuestionLeavesTelegram(t *testing.T) {
	c := newBuyerChat(t)
	at := c.clock.Add(26 * time.Hour)
	ask := func(item string, when time.Time) store.Approval {
		id := c.agreed(item)
		execSQL(t, c.s, `UPDATE negotiations SET wake_at = CASE WHEN id = $1 THEN $2::timestamptz END WHERE finished_at IS NULL`, id, *c.clock)
		claim, err := c.s.ClaimNegotiation(t.Context(), "agent", *c.clock, time.Hour)
		if err != nil || claim.ID != id {
			t.Fatalf("claim %+v %v", claim, err)
		}
		a, err := c.s.Ask(t.Context(), id, claim.ClaimID, buyer.Question{Kind: buyer.AboutConfirm, Note: "Ophalen?",
			Step:      buyer.Step{SeenSeq: claim.EventSeq, Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot dan"}}, To: buyer.PickupPlanned, Pickup: pickupAt(when)},
			ExpiresAt: c.clock.Add(time.Hour)}, *c.clock)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.s.ReleaseNegotiation(t.Context(), id, claim.ClaimID, nil, *c.clock); err != nil {
			t.Fatal(err)
		}
		return a
	}
	old := ask("m1", at)
	later := ask("m2", at.Add(30*24*time.Hour))
	c.send()
	shown := map[string]int64{}
	for _, a := range []store.Approval{old, later} {
		var id int64
		if err := c.s.DB.QueryRow(t.Context(), `SELECT message_id FROM telegram_buyer_messages WHERE approval_id = $1`, a.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		shown[a.ID] = id
	}
	*c.clock = at.Add(buyer.PickupPlaceRetention + time.Hour)
	if _, err := c.s.PruneNegotiations(t.Context(), *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(shown[old.ID]); !strings.Contains(got.Text, neutralText) {
		t.Fatalf("the question with the blanked pickup: %q", got.Text)
	}
	if got := c.bot.message(shown[later.ID]); strings.Contains(got.Text, neutralText) {
		t.Fatalf("the question with a pickup still to come: %q", got.Text)
	}
}

// #101: a pickup moved since: the messages about the old one turn neutral on
// its own time, those about the new one stay.
func TestPickupMovedLeavesTelegram(t *testing.T) {
	c := newBuyerChat(t)
	id := c.agreed("m1")
	at := c.clock.Add(26 * time.Hour)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Tot morgen"}}, To: buyer.PickupPlanned, Pickup: pickupAt(at)})
	c.send()
	first := *c.bot.last()
	later := at.Add(10 * 24 * time.Hour)
	moved := pickupAt(later)
	moved.Place = "Kerkplein 3, Utrecht"
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Later dan"}}, Pickup: moved})
	c.send()
	second := *c.bot.last()
	if second.ID == first.ID || !strings.Contains(second.Text, "Kerkplein") {
		t.Fatalf("the moved pickup's notice: %q", second.Text)
	}
	*c.clock = at.Add(buyer.PickupPlaceRetention + time.Hour)
	if _, err := c.s.PruneNegotiations(t.Context(), *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if got := c.bot.message(first.ID); !strings.Contains(got.Text, neutralText) {
		t.Fatalf("the old pickup's notice: %q", got.Text)
	}
	if got := c.bot.message(second.ID); !strings.Contains(got.Text, "Kerkplein") {
		t.Fatalf("the new pickup's notice: %q", got.Text)
	}
}
