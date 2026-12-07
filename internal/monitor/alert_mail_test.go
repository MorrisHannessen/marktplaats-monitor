package monitor

import (
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/store"
)

// alertMails is the subject and text of the alert emails to address, oldest first.
func alertMails(t *testing.T, s *store.Store, address string) []string {
	t.Helper()
	rows, err := s.DB.Query(t.Context(), `SELECT subject || E'\n' || text_body FROM emails WHERE address = $1 AND kind = 'alert' ORDER BY created_at, id`, address)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatal(err)
		}
		out = append(out, text)
	}
	return out
}

func (l *telegramLoop) mailer() *AlertMailer {
	return &AlertMailer{Store: l.s, Site: "https://monitor.example", Now: func() time.Time { return *l.clock }}
}

func (l *telegramLoop) mailDue() {
	l.t.Helper()
	if err := l.mailer().SendDue(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
}

func alertState(t *testing.T, s *store.Store, watch string) (state string, emailed bool) {
	t.Helper()
	var at *time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT state, emailed_at FROM alerts WHERE watch_id = $1 ORDER BY created_at DESC LIMIT 1`, watch).Scan(&state, &at); err != nil {
		t.Fatal(err)
	}
	return state, at != nil
}

func TestAlertsByEmailWithoutTelegram(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	product := l.product(ann, "PS5 Slim", 30000)
	settings, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, l.clock.Add(-time.Minute))
	if err != nil || !settings.Email || settings.Telegram {
		t.Fatalf("%+v %v", settings, err)
	}
	queueAlert(t, product, "m1", *l.clock)

	l.mailDue()
	mails := alertMails(t, l.s, "ann@example.com")
	if len(mails) != 1 {
		t.Fatalf("%d emails", len(mails))
	}
	for _, want := range []string{"Nieuw: PS5 disc console voor €200 vraagprijs", "https://www.marktplaats.nl/v/games/m1", "Utrecht", "https://monitor.example/account"} {
		if !strings.Contains(mails[0], want) {
			t.Errorf("no %q in %s", want, mails[0])
		}
	}
	// Without a chat the email delivers it: sent, and not again.
	if state, emailed := alertState(t, l.s, product.Store.WatchID); state != "sent" || !emailed {
		t.Fatalf("alert %s, emailed %v", state, emailed)
	}
	// A next deal waits ten minutes after an email.
	queueAlert(t, product, "m2", l.clock.Add(time.Second))
	l.mailDue()
	if n := len(alertMails(t, l.s, "ann@example.com")); n != 1 {
		t.Fatalf("%d emails within ten minutes", n)
	}
	*l.clock = l.clock.Add(11 * time.Minute)
	l.mailDue()
	if mails := alertMails(t, l.s, "ann@example.com"); len(mails) != 2 || !strings.Contains(mails[1], "/v/games/m2") || strings.Contains(mails[1], "/v/games/m1") {
		t.Fatalf("%q", mails)
	}

	// Off without Telegram: alerts stop and what waits is cancelled.
	queueAlert(t, product, "m3", l.clock.Add(time.Second))
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, false, *l.clock); err != nil {
		t.Fatal(err)
	}
	if state, _ := alertState(t, l.s, product.Store.WatchID); state != "cancelled" {
		t.Fatalf("waiting alert after off: %s", state)
	}
	var on bool
	if err := l.s.DB.QueryRow(t.Context(), `SELECT alerts_enabled FROM watches WHERE id = $1`, product.Store.WatchID).Scan(&on); err != nil || on {
		t.Fatalf("alerts still on: %v %v", on, err)
	}
}

func TestAlertsByEmailNextToTelegram(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	product := l.product(ann, "PS5 Slim", 30000)
	l.linkTo(ann, 555)
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, l.clock.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	queueAlert(t, product, "m1", *l.clock)

	// Telegram checks it first: the email waits for it.
	l.mailDue()
	if n := len(alertMails(t, l.s, "ann@example.com")); n != 0 {
		t.Fatalf("%d emails before Telegram", n)
	}
	l.sendDue(l.sender())
	if sent := l.bot.sent(); len(sent) != 1 {
		t.Fatalf("telegram: %+v", sent)
	}
	l.mailDue()
	if n := len(alertMails(t, l.s, "ann@example.com")); n != 1 {
		t.Fatalf("%d emails after Telegram", n)
	}

	// Unlinking Telegram keeps the alerts on: they go on by email.
	if _, err := l.s.UnlinkTelegram(t.Context(), ann.ID, *l.clock); err != nil {
		t.Fatal(err)
	}
	var on bool
	if err := l.s.DB.QueryRow(t.Context(), `SELECT alerts_enabled FROM watches WHERE id = $1`, product.Store.WatchID).Scan(&on); err != nil || !on {
		t.Fatalf("alerts off after unlinking: %v %v", on, err)
	}
}

func TestAlertsByEmailNeedEmail(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	l.s.MailOff = true
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, *l.clock); err == nil {
		t.Fatal("email alerts while email is off")
	}
}

// With email alerts on and no Telegram, products save and get alerts like
// with a chat: email is a way for alerts to go.
func TestEmailAlertsCountAsAWayForAlertsToGo(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, *l.clock); err != nil {
		t.Fatal(err)
	}
	product := l.product(ann, "PS5 Slim", 30000)
	view := mustView(t, product)
	view.Config.Notifications.Enabled = true
	if _, err := product.Update(view.Config, view.Revision); err != nil {
		t.Fatalf("saving with alerts on: %v", err)
	}
	if st := mustStatus(t, product); st.LastActionError != "" {
		t.Fatalf("the product says %q", st.LastActionError)
	}
	dash, err := l.f.DashboardFor(ann)
	if err != nil || !dash.Telegram.Ready || dash.Telegram.Chat || !dash.Telegram.Email {
		t.Fatalf("%+v %v", dash.Telegram, err)
	}
}

// Telegram down or waiting: after a wait the email takes the alert, and leaves
// it pending for Telegram.
func TestEmailTakesOverWhenTelegramCantDeliver(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	product := l.product(ann, "PS5 Slim", 30000)
	l.linkTo(ann, 555)
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, l.clock.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	queueAlert(t, product, "m1", *l.clock)
	l.mailDue()
	if n := len(alertMails(t, l.s, "ann@example.com")); n != 0 {
		t.Fatalf("%d emails before the wait", n)
	}
	*l.clock = l.clock.Add(11 * time.Minute)
	l.mailDue()
	if n := len(alertMails(t, l.s, "ann@example.com")); n != 1 {
		t.Fatalf("%d emails after the wait", n)
	}
	if state, emailed := alertState(t, l.s, product.Store.WatchID); state != "pending" || !emailed {
		t.Fatalf("alert %s, emailed %v", state, emailed)
	}
}

// set_alerts on while it is on drops nothing and turns nothing back on.
func TestEmailAlertsOnTwiceChangesNothing(t *testing.T) {
	l := newTelegramLoop(t)
	ann := normalAccount(t, l.f, "ann@example.com")
	product := l.product(ann, "PS5 Slim", 30000)
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, l.clock.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	queueAlert(t, product, "m1", l.clock.Add(-time.Minute))
	execSQL(t, l.s, `UPDATE watches SET alerts_enabled = false WHERE id = $1`, product.Store.WatchID)
	if _, err := l.s.SetAlertEmail(t.Context(), ann.ID, true, *l.clock); err != nil {
		t.Fatal(err)
	}
	var on bool
	if err := l.s.DB.QueryRow(t.Context(), `SELECT alerts_enabled FROM watches WHERE id = $1`, product.Store.WatchID).Scan(&on); err != nil || on {
		t.Fatalf("a muted product came back on: %v %v", on, err)
	}
	var since time.Time
	if err := l.s.DB.QueryRow(t.Context(), `SELECT alert_email_since FROM users WHERE id = $1`, ann.ID).Scan(&since); err != nil || since.After(l.clock.Add(-30*time.Minute)) {
		t.Fatalf("since moved to %v %v", since, err)
	}
}
