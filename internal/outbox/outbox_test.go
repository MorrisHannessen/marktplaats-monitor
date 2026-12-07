package outbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testkit.DropTemplate()
	os.Exit(code)
}

// fakeMailer keeps what it sends, and fails while fail is set.
type fakeMailer struct {
	mu    sync.Mutex
	sent  []mail.Envelope
	fail  error
	pause time.Duration
}

func (f *fakeMailer) Send(ctx context.Context, e mail.Envelope) error {
	time.Sleep(f.pause)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.sent = append(f.sent, e)
	return nil
}

func (f *fakeMailer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// withResetEmail returns a store whose outbox holds one reset email for
// ik@voorbeeld.nl, queued at now.
func withResetEmail(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	s, err := store.OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAccount("ik@voorbeeld.nl", "old password 123", i18n.NL); err != nil {
		t.Fatal(err)
	}
	if _, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", "https://monitor.example", now); err != nil || outcome != store.ResetSent {
		t.Fatal(outcome, err)
	}
	return s
}

func TestSendsADueEmailOnce(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	var logs bytes.Buffer
	mailer := &fakeMailer{}
	sender := &Sender{Store: s, Mail: mailer, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	for range 2 {
		if err := sender.SendDue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if mailer.count() != 1 {
		t.Fatalf("sent %d, want 1", mailer.count())
	}
	e := mailer.sent[0]
	if e.To != "ik@voorbeeld.nl" || e.Subject != "Kies een nieuw wachtwoord" || !strings.Contains(e.Text, "https://monitor.example/nieuw-wachtwoord#t=") || e.ID == "" {
		t.Fatalf("envelope %+v", e)
	}
	if strings.Contains(logs.String(), "voorbeeld.nl") || strings.Contains(logs.String(), "#t=") {
		t.Fatalf("the log shows the address or the link:\n%s", logs.String())
	}
}

func TestAFailureWaitsAndTriesAgain(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	var logs bytes.Buffer
	mailer := &fakeMailer{fail: errors.New("550 5.1.1 <ik@voorbeeld.nl>: mailbox unavailable")}
	clock := now
	sender := &Sender{Store: s, Mail: mailer, Now: func() time.Time { return clock }, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := s.DB.QueryRow(t.Context(), `SELECT last_error FROM emails`).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	// The provider's error quotes the address; neither the outbox nor the log keeps it.
	if strings.Contains(reason, "voorbeeld.nl") || !strings.Contains(reason, "[address]") || strings.Contains(logs.String(), "voorbeeld.nl") {
		t.Fatalf("reason %q, log %s", reason, logs.String())
	}
	mailer.fail = nil
	clock = now.Add(20 * time.Second)
	if err := sender.SendDue(t.Context()); err != nil || mailer.count() != 0 {
		t.Fatalf("sent %d before the 30-second wait (%v)", mailer.count(), err)
	}
	clock = now.Add(31 * time.Second)
	if err := sender.SendDue(t.Context()); err != nil || mailer.count() != 1 {
		t.Fatalf("sent %d after the wait (%v), want 1", mailer.count(), err)
	}
}

// An email the first provider refuses goes out through the fallback at once,
// the same email with the same ID, and the log says which one sent it.
func TestTheFallbackSendsWhatTheFirstRefuses(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	var logs bytes.Buffer
	first := &fakeMailer{fail: errors.New("450 4.7.0 <ik@voorbeeld.nl>: daily sending quota exceeded")}
	fallback := &fakeMailer{}
	sender := &Sender{Store: s, Mail: first, Fallback: fallback, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fallback.count() != 1 || fallback.sent[0].To != "ik@voorbeeld.nl" || fallback.sent[0].ID == "" {
		t.Fatalf("the fallback sent %+v", fallback.sent)
	}
	var sent bool
	if err := s.DB.QueryRow(t.Context(), `SELECT sent_at IS NOT NULL FROM emails`).Scan(&sent); err != nil || !sent {
		t.Fatalf("marked sent %v (%v)", sent, err)
	}
	if !strings.Contains(logs.String(), "provider=fallback") || !strings.Contains(logs.String(), "quota exceeded") || strings.Contains(logs.String(), "voorbeeld.nl") {
		t.Fatalf("log:\n%s", logs.String())
	}
	// While the first works again, the fallback gets nothing.
	first.fail = nil
	if _, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", "https://monitor.example", now); err != nil || outcome != store.ResetSent {
		t.Fatal(outcome, err)
	}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if first.count() != 1 || fallback.count() != 1 || !strings.Contains(logs.String(), "provider=first") {
		t.Fatalf("first sent %d, fallback %d, want 1 and 1; log:\n%s", first.count(), fallback.count(), logs.String())
	}
}

// When both refuse, the email waits and is tried again, and the outbox keeps
// both reasons, without the address.
func TestBothProvidersFailing(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	first := &fakeMailer{fail: errors.New("450 quota exceeded for <ik@voorbeeld.nl>")}
	fallback := &fakeMailer{fail: errors.New("421 try again later")}
	sender := &Sender{Store: s, Mail: first, Fallback: fallback, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	var reason string
	var sent bool
	if err := s.DB.QueryRow(t.Context(), `SELECT last_error, sent_at IS NOT NULL FROM emails`).Scan(&reason, &sent); err != nil {
		t.Fatal(err)
	}
	if sent || !strings.Contains(reason, "quota exceeded") || !strings.Contains(reason, "try again later") || strings.Contains(reason, "voorbeeld.nl") {
		t.Fatalf("sent %v, reason %q", sent, reason)
	}
}

// A bad address isn't the provider's fault: the fallback doesn't get it.
func TestABadAddressSkipsTheFallback(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	fallback := &fakeMailer{}
	sender := &Sender{Store: s, Mail: &fakeMailer{fail: mail.ErrBadAddress}, Fallback: fallback, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if fallback.count() != 0 {
		t.Fatalf("the fallback sent %d", fallback.count())
	}
}

// A message from the contact form goes out with the visitor's address as its
// Reply-To, which the log doesn't show and the outbox doesn't keep.
func TestAContactEmailCarriesItsReplyTo(t *testing.T) {
	now := time.Now()
	s, err := store.OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.QueueContact(t.Context(), "contact@monitor.example", "bezoeker@voorbeeld.nl", i18n.NL, "Een goede vraag.", now); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	mailer := &fakeMailer{}
	sender := &Sender{Store: s, Mail: mailer, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if mailer.count() != 1 || mailer.sent[0].To != "contact@monitor.example" || mailer.sent[0].ReplyTo != "bezoeker@voorbeeld.nl" {
		t.Fatalf("sent %+v", mailer.sent)
	}
	if strings.Contains(logs.String(), "voorbeeld.nl") || !strings.Contains(logs.String(), "kind=contact") {
		t.Fatalf("log:\n%s", logs.String())
	}
	var kept int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails WHERE reply_to IS NOT NULL`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("%d rows keep the Reply-To (%v)", kept, err)
	}
}

// An address the provider can't take is given up at once, and the round goes
// on with the next email.
func TestABadAddressIsGivenUp(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	mailer := &fakeMailer{fail: fmt.Errorf("checking it: %w", mail.ErrBadAddress)}
	sender := &Sender{Store: s, Mail: mailer, Now: func() time.Time { return now }}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	var given bool
	var text string
	if err := s.DB.QueryRow(t.Context(), `SELECT failed_at IS NOT NULL, text_body FROM emails`).Scan(&given, &text); err != nil || !given || text != "" {
		t.Fatalf("given up %v, text %q (%v)", given, text, err)
	}
}

func TestBackoffGrows(t *testing.T) {
	for attempts, want := range map[int]time.Duration{0: 30 * time.Second, 1: 30 * time.Second, 2: 2 * time.Minute, 3: 10 * time.Minute, 9: 10 * time.Minute} {
		if got := backoffAfter(attempts); got != want {
			t.Errorf("after %d attempts: %v, want %v", attempts, got, want)
		}
	}
}

// Without SMTP settings nothing is sent, and an email past its link's hour is
// given up rather than sent late once SMTP is set up.
func TestWithoutSMTPEmailsWaitAndExpire(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	clock := now.Add(store.ResetLinkLifetime + time.Second)
	sender := &Sender{Store: s, Now: func() time.Time { return clock }}
	if err := sender.SendDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	mailer := &fakeMailer{}
	sender.Mail = mailer
	if err := sender.SendDue(t.Context()); err != nil || mailer.count() != 0 {
		t.Fatalf("sent %d expired emails (%v)", mailer.count(), err)
	}
}

// Two web copies: the lock lets one send, so the email goes out once.
func TestTwoCopiesSendOnce(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	mailer := &fakeMailer{pause: 200 * time.Millisecond}
	var wg sync.WaitGroup
	for range 2 {
		sender := &Sender{Store: s, Mail: mailer, Now: func() time.Time { return now }}
		wg.Go(func() {
			if err := sender.SendDue(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if mailer.count() != 1 {
		t.Fatalf("sent %d, want 1", mailer.count())
	}
}

func TestWithoutAddresses(t *testing.T) {
	if got := withoutAddresses(`550 <ik@voorbeeld.nl> unknown; also "x.y@z.example"`); strings.Contains(got, "@") {
		t.Fatalf("%q still has an address", got)
	}
}

// The loop deletes OAuth clients nobody used in a day, at most every 10
// minutes, keeping ones with a grant (#110).
func TestCleansUpUnusedOAuthClients(t *testing.T) {
	now := time.Now()
	s := withResetEmail(t, now)
	clock := now
	add := func(id string, age time.Duration) {
		if _, err := s.DB.Exec(t.Context(), `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at)
			VALUES ($1, 'registered', 'X', ARRAY['https://app.example/cb'], '203.0.113.5', $2)`, id, clock.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (n int) {
		if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_clients WHERE kind = 'registered'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	add("mmc_old", 25*time.Hour)
	add("mmc_new", time.Hour)
	sender := &Sender{Store: s, Now: func() time.Time { return clock }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := sender.SendDue(t.Context()); err != nil || count() != 1 {
		t.Fatalf("%d clients left (%v), want the new one", count(), err)
	}
	add("mmc_old2", 25*time.Hour)
	clock = clock.Add(time.Minute)
	if err := sender.SendDue(t.Context()); err != nil || count() != 2 {
		t.Fatalf("cleaned again within 10 minutes: %d clients (%v)", count(), err)
	}
	clock = clock.Add(10 * time.Minute)
	if err := sender.SendDue(t.Context()); err != nil || count() != 1 {
		t.Fatalf("%d clients after 10 minutes (%v), want 1", count(), err)
	}
}
