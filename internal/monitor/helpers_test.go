package monitor

import (
	"context"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// testStore returns a web app's store (no scraper) on fresh databases, without
// a watch yet: the first mustRecord or ensureWatch makes one.
func testStore(t testing.TB) *store.Store {
	t.Helper()
	s, err := store.OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// setBotToken stores the shared bot's token, or removes it when token is "",
// without asking Telegram which bot it is: the update loop finds that out itself.
func setBotToken(t testing.TB, s *store.Store, token string) {
	t.Helper()
	if token == "" {
		if _, err := s.DB.Exec(t.Context(), `DELETE FROM telegram_credentials`); err != nil {
			t.Fatal(err)
		}
		return
	}
	sealed, err := s.Keys.Seal(store.PlaceTelegramToken, []byte(token))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Queries.SaveTelegramCredentials(t.Context(), sealed); err != nil {
		t.Fatal(err)
	}
}

// reopen returns a new store for the same watch, as after a restart.
func reopen(t testing.TB, s *store.Store) *store.Store {
	t.Helper()
	again, err := store.OpenStore(t.Context(), s.DB, s.Mongo, s.ScraperID, s.Keys)
	if err != nil {
		t.Fatal(err)
	}
	return again.ForWatch(s.WatchID)
}

// testAdmin is the account the tests' watches belong to.
func testAdmin(t testing.TB, s *store.Store) store.Account {
	t.Helper()
	return store.Account{ID: testkit.Admin(t, s.DB), Email: testkit.AdminEmail, Role: store.RoleAdmin}
}

// ensureWatch gives a store without a watch one of the test admin, with cfg.
func ensureWatch(t testing.TB, s *store.Store, cfg config.Config) {
	t.Helper()
	if s.WatchID != "" {
		return
	}
	id, err := s.CreateWatch(t.Context(), s.Queries, cfg, testkit.Admin(t, s.DB))
	if err != nil {
		t.Fatal(err)
	}
	s.WatchID = id
}

// execSQL runs a statement against the store's Postgres database.
func execSQL(t testing.TB, s *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := s.DB.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// linkChat gives an account a chat for its alerts.
func linkChat(t testing.TB, s *store.Store, userID string, chat int64) {
	t.Helper()
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', now())`, userID, chat)
}

func ptr[T any](value T) *T { return &value }

// Existing tests continue to cover the explicitly supported manual-filter mode.
// Price-first defaults and their additional safeguards have their own tests.
func manualTestConfig() config.Config {
	c := config.DefaultConfig()
	c.Search.Discovery = "manual"
	return c
}
func sample(id string, price int64) marktplaats.Product {
	return marktplaats.Product{ID: id, Title: "PS5 disc console", Description: "Working console", URL: "https://www.marktplaats.nl/v/games/" + id, PriceCents: ptr(price), PriceType: "FIXED", City: "Utrecht", CategoryID: 2954}
}
func mustRecord(t *testing.T, s *store.Store, p []marktplaats.Product, c config.Config, now time.Time) store.CollectionResult {
	t.Helper()
	ensureWatch(t, s, c)
	result, err := s.Record(context.Background(), p, c, now)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

type fakeNotifier struct {
	Calls    int
	Err      error
	Messages []string
}

func (n *fakeNotifier) Send(ctx context.Context, text string) error {
	n.Calls++
	n.Messages = append(n.Messages, text)
	return n.Err
}

func noSleep(context.Context, time.Duration) error { return nil }

// testManager returns the manager of a watch of the test admin, on fresh
// databases, without Telegram.
func testManager(t *testing.T) *Manager {
	t.Helper()
	s := testStore(t)
	ensureWatch(t, s, manualTestConfig())
	m, err := NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func testFleet(t *testing.T) *Fleet {
	t.Helper()
	return NewFleet(testManager(t))
}

func mustView(t *testing.T, m *Manager) SettingsView {
	t.Helper()
	v, err := m.View()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustStatus(t *testing.T, m *Manager) RuntimeView {
	t.Helper()
	st, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// flush sends the watch's pending alerts with settings c at now.
func flush(s *store.Store, c config.Config, n notify.Notifier, now time.Time) error {
	sender := &Sender{Now: func() time.Time { return now }, Sleep: noSleep}
	return sender.Flush(context.Background(), s, c, 0, n)
}

// buyerAdmin makes an account an admin with the AI buyer on (#83).
func buyerAdmin(t testing.TB, s *store.Store, account string) {
	t.Helper()
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, account)
	testkit.EnableBuyer(t, s.DB, account)
}
