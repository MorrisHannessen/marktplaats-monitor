package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/testkit"
)

func take(t *testing.T, s *Store, kind mail.Kind, now time.Time) error {
	t.Helper()
	return pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error {
		return s.takeMailBudget(t.Context(), db.New(tx), kind, now)
	})
}

// Each group stops at its share of the budget, rounded down: the public
// emails at three quarters, the accounts' links at all of it, the alerts at
// half, the notices a tenth past it (#106). A refusal is counted, although
// its transaction rolls back. The day is the clock hour and the 24 before it.
func TestMailBudgetGroups(t *testing.T) {
	s, now := testStore(t), time.Date(2026, 11, 19, 10, 30, 0, 0, time.UTC)
	s.MailBudget = MailBudget{Hour: 4, Day: 8}
	for i := range 3 {
		if err := take(t, s, mail.KindSignupCode, now); err != nil {
			t.Fatalf("code %d: %v", i, err)
		}
	}
	for _, kind := range []mail.Kind{mail.KindSignupCode, mail.KindAccountExists, mail.KindContact, mail.KindAlert, mail.Kind("new_kind")} {
		if err := take(t, s, kind, now); !errors.Is(err, ErrMailBudget) {
			t.Errorf("%s past its share: %v", kind, err)
		}
	}
	if err := take(t, s, mail.KindPasswordReset, now); err != nil {
		t.Fatalf("the reserve: %v", err)
	}
	if err := take(t, s, mail.KindEmailChange, now); !errors.Is(err, ErrMailBudget) {
		t.Errorf("past the whole budget: %v", err)
	}
	// 110% of 4 is 4: the notices stop too.
	if err := take(t, s, mail.KindPasswordChanged, now); !errors.Is(err, ErrMailBudget) {
		t.Errorf("notice past 110%%: %v", err)
	}
	if u, err := s.MailBudgetUsage(t.Context(), now); err != nil || u.HourSent != 4 || u.DaySent != 4 || u.DayRefused != 6 || u.DayAlertsHeld != 1 {
		t.Fatalf("%+v %v", u, err)
	}
	// The next hour has room for the hour's 4; the hour after has none, for
	// the day.
	for i := range 4 {
		if err := take(t, s, mail.KindPasswordReset, now.Add(time.Hour)); err != nil {
			t.Fatalf("next hour %d: %v", i, err)
		}
	}
	if err := take(t, s, mail.KindPasswordReset, now.Add(2*time.Hour)); !errors.Is(err, ErrMailBudget) {
		t.Errorf("past the day: %v", err)
	}
	// 24 hours on, the 10:00 hour still counts; 25 hours on it doesn't.
	if err := take(t, s, mail.KindPasswordReset, now.Add(24*time.Hour)); !errors.Is(err, ErrMailBudget) {
		t.Errorf("24 hours on: %v", err)
	}
	if err := take(t, s, mail.KindPasswordReset, now.Add(25*time.Hour)); err != nil {
		t.Errorf("25 hours on: %v", err)
	}
}

// A notice past the budget, or past NoticesPerDay of its kind to one
// account, is skipped: the change it tells of goes ahead.
func TestNoticesPastTheirLimits(t *testing.T) {
	s, now := testStore(t), time.Now()
	user := testkit.Admin(t, s.DB)
	notice := func() error {
		return pgx.BeginFunc(t.Context(), s.DB, func(tx pgx.Tx) error {
			m := mail.Message{Subject: "Wachtwoord gewijzigd", Text: "x", HTML: "<p>x</p>"}
			return s.queueEmail(t.Context(), db.New(tx), user, "ik@voorbeeld.nl", mail.KindPasswordChanged, m, now, now.Add(time.Hour))
		})
	}
	s.MailBudget = MailBudget{Hour: 40, Day: 90}
	for range NoticesPerDay + 2 {
		if err := notice(); err != nil {
			t.Fatal(err)
		}
	}
	if n := countEmails(t, s); n != NoticesPerDay {
		t.Fatalf("%d notices", n)
	}
	execSQL(t, s, `DELETE FROM emails`)
	execSQL(t, s, `DELETE FROM mail_budget`)
	s.MailBudget = MailBudget{Hour: 2, Day: 2}
	for range 3 {
		if err := notice(); err != nil {
			t.Fatal(err)
		}
	}
	if n := countEmails(t, s); n != 2 {
		t.Fatalf("%d notices past 110%% of 2", n)
	}
}

func countEmails(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Refused takes at once on a small pool finish: none needs a second
// connection while it holds the budget's lock.
func TestMailBudgetRefusalsOnASmallPool(t *testing.T) {
	s, now := testStore(t), time.Now()
	config := s.DB.Config().Copy()
	config.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	small, err := OpenStore(t.Context(), pool, s.Mongo, "", s.Keys)
	if err != nil {
		t.Fatal(err)
	}
	small.MailBudget = MailBudget{Hour: 2, Day: 2}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			err := pgx.BeginFunc(ctx, small.DB, func(tx pgx.Tx) error {
				return small.takeMailBudget(ctx, db.New(tx), mail.KindSignupCode, now)
			})
			if err != nil && !errors.Is(err, ErrMailBudget) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if u, err := small.MailBudgetUsage(ctx, now); err != nil || u.HourSent != 1 || u.DayRefused != 7 {
		t.Fatalf("%+v %v", u, err)
	}
}

// Without room, the route's question counts a refusal and says no; while the
// budget is off, everything has room and nothing is counted.
func TestMailBudgetRoom(t *testing.T) {
	s, now := testStore(t), time.Now()
	for range 5 {
		if err := take(t, s, mail.KindSignupCode, now); err != nil {
			t.Fatal("budget off:", err)
		}
	}
	if u, _ := s.MailBudgetUsage(t.Context(), now); u.DaySent != 0 {
		t.Fatalf("counted while off: %+v", u)
	}
	s.MailBudget = MailBudget{Hour: 2, Day: 4}
	if room, err := s.MailBudgetRoom(t.Context(), MailPublic, now); err != nil || !room {
		t.Fatal(room, err)
	}
	if err := take(t, s, mail.KindSignupCode, now); err != nil {
		t.Fatal(err)
	}
	if room, err := s.MailBudgetRoom(t.Context(), MailPublic, now); err != nil || room {
		t.Fatal("public past 75% of 2:", room, err)
	}
	if room, err := s.MailBudgetRoom(t.Context(), MailAccount, now); err != nil || !room {
		t.Fatal("account:", room, err)
	}
	if u, _ := s.MailBudgetUsage(t.Context(), now); u.DayRefused != 1 || u.HourSent != 1 {
		t.Fatalf("%+v", u)
	}
}

// Requests at once never queue past the budget: they take turns.
func TestMailBudgetTakesTurns(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.MailBudget = MailBudget{Hour: 5, Day: 5}
	var wg sync.WaitGroup
	var mu sync.Mutex
	taken := 0
	for range 12 {
		wg.Go(func() {
			err := take(t, s, mail.KindPasswordReset, now)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				taken++
			} else if !errors.Is(err, ErrMailBudget) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if taken != 5 {
		t.Fatalf("%d taken", taken)
	}
}

// A contact message past the budget is refused and leaves nothing queued.
func TestContactPastTheMailBudget(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.MailBudget = MailBudget{Hour: 1, Day: 1}
	if err := s.QueueContact(t.Context(), "contact@monitor.example", "bezoeker@voorbeeld.nl", i18n.NL, "Een goede vraag.", now); !errors.Is(err, ErrMailBudget) {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails`).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// Without room for alerts, an alert email queues and marks nothing, and the
// account waits the usual gap: its alerts stay for the next one. Without a
// Telegram chat, one that would be too old by then is cancelled instead of
// left waiting; the hold is counted apart from refusals.
func TestAlertEmailPastTheMailBudget(t *testing.T) {
	s, admin, _, now := buyerStore(t)
	s.MailBudget = MailBudget{Hour: 2, Day: 4}
	if err := take(t, s, mail.KindPasswordReset, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET alert_email = true WHERE id = $1`, admin)
	old := alertOn(t, s, "m1", now.Add(-AlertEmailMaxAge+alertHoldMargin-time.Minute))
	fresh := alertOn(t, s, "m2", now.Add(-time.Hour))
	m := mail.Message{Subject: "Nieuwe deals", Text: "x", HTML: "<p>x</p>"}
	done := []EmailedAlert{{WatchID: s.WatchID, EventID: "new:m1", Finish: "sent"}, {WatchID: s.WatchID, EventID: "new:m2", Finish: "sent"}}
	if err := s.SendAlertEmail(t.Context(), EmailAccount{ID: admin, Email: "ik@voorbeeld.nl"}, &m, done, now); err != nil {
		t.Fatal(err)
	}
	var emails int
	var sent *time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM emails), alert_email_sent_at FROM users WHERE id = $1`, admin).Scan(&emails, &sent); err != nil {
		t.Fatal(err)
	}
	if emails != 0 || sent == nil || sent.Sub(now).Abs() > time.Millisecond {
		t.Fatalf("emails %d, sent at %v", emails, sent)
	}
	for id, want := range map[string]string{old: "cancelled", fresh: "pending"} {
		var state string
		var emailed *time.Time
		if err := s.DB.QueryRow(t.Context(), `SELECT state, emailed_at FROM alerts WHERE id = $1`, id).Scan(&state, &emailed); err != nil {
			t.Fatal(err)
		}
		if state != want || emailed != nil {
			t.Errorf("alert %s: %s, emailed %v; want %s", id, state, emailed, want)
		}
	}
	if u, _ := s.MailBudgetUsage(t.Context(), now); u.DayAlertsHeld != 1 || u.DayRefused != 0 {
		t.Fatalf("%+v", u)
	}
}

// A take the route's question let through but the budget refused after all
// still counts as a refusal, although its transaction rolls back.
func TestMailBudgetTakeCountsItsRefusal(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.MailBudget = MailBudget{Hour: 4, Day: 8}
	for range 3 {
		if err := take(t, s, mail.KindSignupCode, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := take(t, s, mail.KindContact, now); !errors.Is(err, ErrMailBudget) {
		t.Fatal(err)
	}
	if err := take(t, s, mail.KindAlert, now); !errors.Is(err, ErrMailBudget) {
		t.Fatal(err)
	}
	if u, _ := s.MailBudgetUsage(t.Context(), now); u.HourSent != 3 || u.DayRefused != 1 || u.DayAlertsHeld != 1 {
		t.Fatalf("%+v", u)
	}
}

// Takes on either side of the hour still take turns: the day never goes
// past its budget, as a lock on each hour's own row would let it.
func TestMailBudgetTakesTurnsOverTheHour(t *testing.T) {
	s := testStore(t)
	s.MailBudget = MailBudget{Hour: 5, Day: 5}
	hour := time.Date(2026, 11, 19, 11, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	var mu sync.Mutex
	taken := 0
	for i := range 12 {
		now := hour.Add(-time.Second)
		if i%2 == 1 {
			now = hour.Add(time.Second)
		}
		wg.Go(func() {
			err := take(t, s, mail.KindPasswordReset, now)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				taken++
			} else if !errors.Is(err, ErrMailBudget) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if taken != 5 {
		t.Fatalf("%d taken", taken)
	}
}

// A request that emails nobody takes a slot as one that does, so the
// counter can't tell an address with an account from one without: a reset
// for an unknown address, a second "you already have an account", an
// admin's code sign-in.
func TestMailBudgetCountsWhatEmailsNobody(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.MailBudget = MailBudget{Hour: 40, Day: 90}
	if _, outcome, err := s.RequestReset(t.Context(), "niemand@voorbeeld.nl", "https://monitor.example", now); err != nil || outcome != ResetUnknown {
		t.Fatal(outcome, err)
	}
	if u, _ := s.MailBudgetUsage(t.Context(), now); u.HourSent != 1 {
		t.Fatalf("unknown reset: %+v", u)
	}
	var emails int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails`).Scan(&emails); err != nil || emails != 0 {
		t.Fatal(emails, err)
	}
	// Full: the unknown address is refused like a known one.
	s.MailBudget = MailBudget{Hour: 2, Day: 2}
	if err := take(t, s, mail.KindPasswordReset, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RequestReset(t.Context(), "niemand@voorbeeld.nl", "https://monitor.example", now); !errors.Is(err, ErrMailBudget) {
		t.Fatal(err)
	}
}
