package monitor

import (
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// dealAlert queues an alert for item on the chat's product, with its
// Koopregels on ("ask me everything") or off, and sends it.
func (c *buyerChat) dealAlert(item string, rulesOn bool) tgMessage {
	c.t.Helper()
	ctx := c.t.Context()
	cfg := manualTestConfig()
	cfg.Notifications.Enabled = true
	cfg.Monitor.NotifyExisting = true
	mustRecord(c.t, c.s, []marktplaats.Product{sample(item, 20000)}, cfg, *c.clock)
	execSQL(c.t, c.s, `UPDATE watches SET alerts_enabled = true WHERE id = $1`, c.watch)
	if rulesOn {
		view, err := c.s.BuyRules(ctx, c.watch, c.admin)
		if err != nil {
			c.t.Fatal(err)
		}
		rules := config.DefaultBuyRules()
		rules.Mode = config.BuyModeAsk
		if _, err := c.s.SaveBuyRules(ctx, c.watch, c.admin, rules, view.Revision); err != nil {
			c.t.Fatal(err)
		}
		c.quiet()
	}
	c.send()
	for _, m := range c.bot.sentTo("555") {
		if strings.Contains(m.Text, "PS5 disc console") && strings.Contains(m.Text, "Utrecht") {
			return m
		}
	}
	c.t.Fatalf("no alert sent: %+v", c.bot.sentTo("555"))
	return tgMessage{}
}

// proefrit is the chat's last message that is a dry run's status message.
func (c *buyerChat) proefrit() tgMessage {
	c.t.Helper()
	var found tgMessage
	for _, m := range c.bot.sentTo("555") {
		if strings.HasPrefix(m.Text, "<b>Proefrit</b> · ") {
			found = c.bot.message(m.ID)
		}
	}
	if found.ID == 0 {
		c.t.Fatalf("no proefrit message: %+v", c.bot.sentTo("555"))
	}
	return found
}

func TestLetTheAIBid(t *testing.T) {
	c := newBuyerChat(t)
	alert := c.dealAlert("m79", true)
	if len(alert.Buttons) != 2 || len(alert.Buttons[0]) != 1 || alert.Buttons[0][0].Text != "Laat de AI bieden" ||
		!strings.HasPrefix(alert.Buttons[0][0].Data, "b:") || alert.Buttons[0][0].URL != "" ||
		alert.Buttons[1][0].Text != "Bekijk op Marktplaats" || alert.Buttons[1][0].URL != "https://www.marktplaats.nl/v/games/m79" || alert.Buttons[1][0].Data != "" {
		t.Fatalf("the alert's buttons: %+v", alert.Buttons)
	}
	if strings.Contains(alert.Text, "Open op Marktplaats") {
		t.Fatalf("the link is in the text too: %q", alert.Text)
	}

	// Another chat's press starts nothing.
	c.next++
	c.poll(pressUpdate(c.next, 777, 777, alert.ID, alert.Buttons[0][0].Data))
	if toast := c.bot.toast(); toast != i18n.T(i18n.NL, "buyer.tg.toast.not_yours") {
		t.Fatalf("another chat: %q", toast)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM negotiations`); n != 0 {
		t.Fatal("another chat started one")
	}

	if toast := c.press(alert.ID, alert.Buttons[0][0].Data); toast != "Proefrit gestart" {
		t.Fatalf("the press: %q", toast)
	}
	var id string
	var dry bool
	if err := c.s.DB.QueryRow(t.Context(), `SELECT id, dry_run FROM negotiations WHERE item_id = 'm79'`).Scan(&id, &dry); err != nil || !dry {
		t.Fatalf("not a dry run: %v", err)
	}
	if toast := c.press(alert.ID, alert.Buttons[0][0].Data); toast != "De AI onderhandelt hier al" {
		t.Fatalf("a second press: %q", toast)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM negotiations`); n != 1 {
		t.Fatalf("%d negotiations after two presses", n)
	}

	// The proefrit message comes at once, as drawn.
	c.send()
	status := c.proefrit()
	if status.Text != "<b>Proefrit</b> · PS5 disc console\nDe AI beslist mee, er wordt nog niets verstuurd.\n" || len(status.Buttons) != 0 {
		t.Fatalf("the proefrit message: %q", status.Text)
	}
	// What the AI decides shows, and nothing is sent.
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Hoi, is hij er nog? <3"}}, Reason: "openen"})
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendBid, AmountCents: 18000}}, Reason: "bieden"})
	c.send()
	status = c.bot.message(status.ID)
	if !strings.Contains(status.Text, "Niet verstuurd: <i>“Hoi, is hij er nog? &lt;3”</i>") || !strings.Contains(status.Text, "Niet verstuurd: bod "+i18n.Euro(i18n.NL, 18000)) {
		t.Fatalf("the proefrit's decisions: %q", status.Text)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM buyer_actions WHERE status <> 'dry_run'`); n != 0 {
		t.Fatalf("%d actions to send in a dry run", n)
	}
	// A step without a reason adds no event, and still shows.
	var seq int64
	if err := c.s.DB.QueryRow(t.Context(), `SELECT event_seq FROM negotiations WHERE id = $1`, id).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	*c.clock = c.clock.Add(time.Minute)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Nog één"}}})
	if n := countRows(t, c.s, `SELECT count(*) FROM negotiations WHERE id = $1 AND event_seq = $2`, id, seq); n != 1 {
		t.Fatal("the step without a reason added an event")
	}
	*c.clock = c.clock.Add(time.Minute)
	c.send()
	if status = c.bot.message(status.ID); !strings.Contains(status.Text, "Nog één") {
		t.Fatalf("a step without an event: %q", status.Text)
	}

	// After a quiet day it ends, without a push of its own.
	before := len(c.bot.sentTo("555"))
	*c.clock = c.clock.Add(store.DryRunIdle + time.Hour)
	if _, err := c.s.PruneNegotiations(t.Context(), *c.clock); err != nil {
		t.Fatal(err)
	}
	c.send()
	if status = c.bot.message(status.ID); !strings.Contains(status.Text, "Proefrit afgelopen") {
		t.Fatalf("the stop: %q", status.Text)
	}
	if after := len(c.bot.sentTo("555")); after != before {
		t.Fatalf("the stop sent %d messages", after-before)
	}
}

// Without the Koopregels, or for an account that can't use the buyer, the
// alert is as before.
func TestNoAIButtonWithoutTheBuyer(t *testing.T) {
	c := newBuyerChat(t)
	alert := c.dealAlert("m79", false)
	if len(alert.Buttons) != 0 || !strings.Contains(alert.Text, "Open op Marktplaats") {
		t.Fatalf("Koopregels off: %+v", alert)
	}
	// An old button, with the Koopregels off, or on an alert that is gone.
	if toast := c.press(alert.ID, notify.AlertData(alertID(t, c.s, "m79"))); toast != i18n.T(i18n.NL, "buyer.tg.toast.rules_off") {
		t.Fatalf("Koopregels off: %q", toast)
	}
	if toast := c.press(alert.ID, notify.AlertData("01a1f0cb-7236-7154-b03e-248d111c3b7b")); toast != i18n.T(i18n.NL, "buyer.tg.toast.alert_gone") {
		t.Fatalf("an alert that is gone: %q", toast)
	}
	view, err := c.s.BuyRules(t.Context(), c.watch, c.admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.s.SaveBuyRules(t.Context(), c.watch, c.admin, c.rules(), view.Revision); err != nil {
		t.Fatal(err)
	}
	c.quiet()
	execSQL(t, c.s, `UPDATE users SET role = 'user' WHERE id = $1`, c.admin)
	other := c.dealAlert("m80", false)
	if len(other.Buttons) != 0 {
		t.Fatalf("not an admin: %+v", other.Buttons)
	}
	// An old button on such an account starts nothing.
	if toast := c.press(other.ID, notify.AlertData(alertID(t, c.s, "m80"))); toast != i18n.T(i18n.NL, "buyer.tg.toast.off") {
		t.Fatalf("a press without the buyer: %q", toast)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM negotiations`); n != 0 {
		t.Fatal("started without the buyer")
	}
}

func alertID(t *testing.T, s *store.Store, item string) string {
	t.Helper()
	var id string
	if err := s.DB.QueryRow(t.Context(), `SELECT id FROM alerts WHERE item_id = $1`, item).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A dry run's question says it is one, and so does its Ja.
func TestADryRunsQuestion(t *testing.T) {
	c := newBuyerChat(t)
	a := c.ask("m79", time.Hour)
	execSQL(t, c.s, `UPDATE negotiations SET dry_run = true WHERE id = $1`, a.NegotiationID)
	c.send()
	var q tgMessage
	for _, m := range c.bot.sentTo("555") {
		if len(m.Buttons) > 0 && m.Buttons[0][0].Data == notify.QuestionData(a.ID, 'y') {
			q = m
		}
	}
	if !strings.HasPrefix(q.Text, "<b>Proefrit</b> · <b>") {
		t.Fatalf("the question: %q", q.Text)
	}
	if toast := c.press(q.ID, notify.QuestionData(a.ID, 'y')); toast != "Proefrit, er gaat niets uit · Ja: bieden: "+i18n.Euro(i18n.NL, 27000) {
		t.Fatalf("Ja: %q", toast)
	}
	if n := countRows(t, c.s, `SELECT count(*) FROM buyer_actions WHERE status <> 'dry_run'`); n != 0 {
		t.Fatalf("%d actions to send after a dry run's Ja", n)
	}
}

// A relink with an open dry run sends nothing about its past: no empty
// Proefrit message, and later only what it decides after the link.
func TestARelinkWithAnOpenDryRun(t *testing.T) {
	c := newBuyerChat(t)
	ctx := t.Context()
	alert := c.dealAlert("m79", true)
	c.press(alert.ID, alert.Buttons[0][0].Data)
	var id string
	if err := c.s.DB.QueryRow(ctx, `SELECT id FROM negotiations WHERE item_id = 'm79'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	*c.clock = c.clock.Add(time.Minute)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Voor de link"}}})
	c.send()
	c.proefrit()

	*c.clock = c.clock.Add(time.Minute)
	code, _, err := c.s.NewTelegramCode(ctx, c.admin, *c.clock)
	if err != nil {
		t.Fatal(err)
	}
	if linked, err := c.s.LinkTelegramChat(ctx, 0, code, c.chat, "Sam", *c.clock); err != nil || !linked.Linked {
		t.Fatalf("link %+v %v", linked, err)
	}
	*c.clock = c.clock.Add(time.Minute)
	before := c.bot.count()
	c.send()
	if n := c.bot.count(); n != before {
		t.Fatalf("%d new messages after the link: %+v", n-before, c.bot.last())
	}

	*c.clock = c.clock.Add(time.Minute)
	c.step(id, buyer.Step{Send: []buyer.Send{{Kind: buyer.SendMessage, Text: "Na de link"}}})
	*c.clock = c.clock.Add(time.Minute)
	c.send()
	got := c.bot.last()
	if !strings.HasPrefix(got.Text, "<b>Proefrit</b>") || !strings.Contains(got.Text, "Na de link") || strings.Contains(got.Text, "Voor de link") {
		t.Fatalf("after the link: %q", got.Text)
	}
}

// The proefrit message in English, with what one step decided in its own
// order (#79).
func TestTheProefritMessageInEnglish(t *testing.T) {
	now := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute)
	n := db.StatusViewRow{DryRun: true, Title: "PS5 <disc>", State: string(buyer.Contacted)}
	unsent := []db.BuyerAction{ // newest first, as the query gives them
		{Seq: 2, Kind: string(buyer.SendBid), AmountCents: ptr(int64(18000)), CreatedAt: at},
		{Seq: 1, Kind: string(buyer.SendMessage), Body: "Hi, still there?", CreatedAt: at},
	}
	text := statusHTML(i18n.EN, n, nil, unsent, now)
	if !strings.HasPrefix(text, "<b>Trial run</b> · PS5 &lt;disc&gt;\nThe AI decides along, nothing is sent yet.\n") {
		t.Fatalf("the heading: %q", text)
	}
	message, bid := strings.Index(text, "Not sent: <i>“Hi, still there?”</i>"), strings.Index(text, "Not sent: bid "+i18n.Euro(i18n.EN, 18000))
	if message < 0 || bid < 0 || message > bid {
		t.Fatalf("the step's order: %q", text)
	}
}
