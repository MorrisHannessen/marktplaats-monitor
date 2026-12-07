package monitor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

func TestFailedAlertSurvivesReopenAndKnownID(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	now := time.Now()
	mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, c, now)
	n := &fakeNotifier{Err: &marktplaats.RequestError{Message: "offline", RetryAfter: 600 * time.Second}}
	if flush(s, c, n, now) == nil {
		t.Fatal("expected delivery failure")
	}
	s = reopen(t, s)
	now = now.Add(11 * time.Minute)
	mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, c, now)
	n.Err = nil
	if err := flush(s, c, n, now); err != nil {
		t.Fatal(err)
	}
	if err := flush(s, c, n, now); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Status()
	if st.SentAlerts != 1 || st.PendingAlerts != 0 || n.Calls != 2 {
		t.Fatalf("%+v calls=%d", st, n.Calls)
	}
}

func TestStaleOrNoLongerMatchingAlertCancelled(t *testing.T) {
	for _, reason := range []string{"stale", "filter", "changed price", "changed query"} {
		t.Run(reason, func(t *testing.T) {
			s := testStore(t)
			c := manualTestConfig()
			c.Notifications.Enabled = true
			c.Monitor.NotifyExisting = true
			now := time.Now()
			mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, c, now)
			switch reason {
			case "stale":
				now = now.Add(2 * time.Hour)
			case "filter":
				c.Notifications.MaxPrice = ptr(marktplaats.Money(10000))
			case "changed price":
				mustRecord(t, s, []marktplaats.Product{sample("m1", 21000)}, c, now)
			case "changed query":
				c.Search.Query = "switch"
			}
			n := &fakeNotifier{}
			if err := flush(s, c, n, now); err != nil {
				t.Fatal(err)
			}
			st, _ := s.Status()
			if n.Calls != 0 || st.PendingAlerts != 0 {
				t.Fatalf("sent stale job: %+v", st)
			}
		})
	}
}

// slowNotifier takes a while per message, so two senders overlap.
type slowNotifier struct {
	mu       sync.Mutex
	messages []string
}

func (n *slowNotifier) Send(_ context.Context, text string) error {
	time.Sleep(50 * time.Millisecond)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.messages = append(n.messages, text)
	return nil
}

// Two web copies send at the same time: each alert goes out once.
func TestTwoSendersSendEachAlertOnce(t *testing.T) {
	m := testManager(t)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	setBotToken(t, m.Store, "123:FAKE_TOKEN")
	linkChat(t, m.Store, testAdmin(t, m.Store).ID, 456)
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	products := []marktplaats.Product{}
	for i := range 4 {
		products = append(products, sample(fmt.Sprintf("m%d", i), int64(20000+i)))
	}
	now := time.Now()
	if r := mustRecord(t, m.Store, products, c, now); r.Queued != 4 {
		t.Fatal(r)
	}
	// The alerts of a watch with alerts turned off are not sent.
	other := addWatch(t, NewFleet(m), "bicycle")
	mustRecord(t, other.Store, products[:1], c, now)
	n := &slowNotifier{}
	var wg sync.WaitGroup
	for range 2 {
		sender := &Sender{Store: reopen(t, m.Store), Notifier: n, Now: func() time.Time { return now }, Sleep: noSleep}
		wg.Go(func() {
			if err := sender.SendDue(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	st := mustStatus(t, m)
	if len(n.messages) != 4 || st.SentAlerts != 4 || st.PendingAlerts != 0 {
		t.Fatalf("sent %d messages, status %+v", len(n.messages), st)
	}
	if pending, _ := other.Store.Pending(); len(pending) != 1 {
		t.Fatal("alert of a watch with alerts off was sent or lost")
	}
}

// A settings save while alerts go out stops the round: the rest wait for the
// next one, which uses the new settings.
func TestSenderStopsWhenSettingsChange(t *testing.T) {
	m := testManager(t)
	setBotToken(t, m.Store, "123:FAKE_TOKEN")
	linkChat(t, m.Store, testAdmin(t, m.Store).ID, 456)
	c := manualTestConfig()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	v, err := m.Update(c, mustView(t, m).Revision)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if r := mustRecord(t, m.Store, []marktplaats.Product{sample("m1", 20000), sample("m2", 21000), sample("m3", 22000)}, c, now); r.Queued != 3 {
		t.Fatal(r)
	}
	n := &fakeNotifier{}
	saved := false
	sender := &Sender{Store: m.Store, Notifier: n, Now: func() time.Time { return now }}
	// The user saves after the first message went out.
	sender.Sleep = func(context.Context, time.Duration) error {
		if !saved {
			saved = true
			c.Notifications.Enabled = false
			if _, err := m.Update(c, v.Revision); err != nil {
				t.Error(err)
			}
		}
		return nil
	}
	if err := sender.SendDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n.Calls != 1 {
		t.Fatalf("%d alerts sent under the old settings", n.Calls)
	}
	// Alerts are off now: the rest are not sent.
	if err := sender.SendDue(context.Background()); err != nil || n.Calls != 1 {
		t.Fatal("alerts sent after they were turned off", n.Calls, err)
	}
}

// While one web copy sends, another one does not: the pacing holds.
func TestOnlyOneWebCopySendsAtATime(t *testing.T) {
	m := testManager(t)
	setBotToken(t, m.Store, "123:FAKE_TOKEN")
	linkChat(t, m.Store, testAdmin(t, m.Store).ID, 456)
	c := manualTestConfig()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustRecord(t, m.Store, []marktplaats.Product{sample("m1", 20000)}, c, now)
	n := &fakeNotifier{}
	other := &Sender{Store: reopen(t, m.Store), Notifier: n, Now: func() time.Time { return now }, Sleep: noSleep}
	ran, err := m.Store.WithSenderLock(context.Background(), func() error {
		return other.SendDue(context.Background())
	})
	if !ran || err != nil || n.Calls != 0 {
		t.Fatal("a second copy sent while the first one held the turn", ran, err, n.Calls)
	}
	if err := other.SendDue(context.Background()); err != nil || n.Calls != 1 {
		t.Fatal("the turn was not given back", err, n.Calls)
	}
}

// Only Telegram refusing a message is a send error, which holds the alerts
// back; a database error is not.
func TestSendErrorsAreToldApart(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	now := time.Now()
	mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, c, now)
	ctx := context.Background()
	var sendErr *store.SendError
	if _, err := s.SendAlert(ctx, "new:m1", 0, func() error { return errors.New("telegram down") }); !errors.As(err, &sendErr) {
		t.Fatal("a refused message is not a send error", err)
	}
	if st, _ := s.Status(); st.PendingAlerts != 1 {
		t.Fatal("the refused alert did not stay pending")
	}
	if _, err := s.ForWatch("not-a-uuid").SendAlert(ctx, "new:m1", 0, func() error { return nil }); err == nil || errors.As(err, &sendErr) {
		t.Fatal("a database error counted as a send error", err)
	}
	if err := flush(s, c, &fakeNotifier{Err: errors.New("telegram down")}, now); err == nil {
		t.Fatal("send failure not reported")
	}
	if st, _ := s.Status(); st.TelegramRetryMS < now.Add(4*time.Minute).UnixMilli() {
		t.Fatalf("Telegram failure did not delay: %+v", st)
	}
}

// While a scraper checks a watch, its alerts wait for the seller, photo and
// AI checks, so they carry the scam risk.
func TestSenderWaitsWhileAScraperChecksTheWatch(t *testing.T) {
	m := testManager(t)
	setBotToken(t, m.Store, "123:FAKE_TOKEN")
	linkChat(t, m.Store, testAdmin(t, m.Store).ID, 456)
	c := manualTestConfig()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mustRecord(t, m.Store, []marktplaats.Product{sample("m1", 20000)}, c, now)
	execSQL(t, m.Store, `UPDATE watches SET locked_by = 'scraper-1', locked_until = now() + interval '1 minute'`)
	n := &fakeNotifier{}
	sender := &Sender{Store: m.Store, Notifier: n, Now: func() time.Time { return now }, Sleep: noSleep}
	if err := sender.SendDue(context.Background()); err != nil || n.Calls != 0 {
		t.Fatal("alert sent while the scraper still checks the watch", n.Calls, err)
	}
	execSQL(t, m.Store, `UPDATE watches SET locked_by = NULL, locked_until = NULL`)
	if err := sender.SendDue(context.Background()); err != nil || n.Calls != 1 {
		t.Fatal("alert not sent after the check", n.Calls, err)
	}
}

// An alert being sent is locked: another web copy that gets to it skips it.
func TestAlertBeingSentIsSkippedElsewhere(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, c, time.Now())
	other := reopen(t, s)
	ctx := context.Background()
	var otherClaimed bool
	var otherErr error
	claimed, err := s.SendAlert(ctx, "new:m1", 0, func() error {
		otherClaimed, otherErr = other.SendAlert(ctx, "new:m1", 0, func() error { return errors.New("sent twice") })
		return nil
	})
	if !claimed || err != nil || otherClaimed || otherErr != nil {
		t.Fatal(claimed, err, otherClaimed, otherErr)
	}
	if again, err := other.SendAlert(ctx, "new:m1", 0, func() error { return errors.New("sent twice") }); again || err != nil {
		t.Fatal("a sent alert was sent again", again, err)
	}
}
