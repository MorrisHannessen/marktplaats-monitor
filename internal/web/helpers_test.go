package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// testStore returns a store on fresh databases, without a watch yet: the first
// mustRecord or ensureWatch makes one.
func testStore(t testing.TB) *store.Store {
	t.Helper()
	s, err := store.OpenStore(t.Context(), testkit.Postgres(t), testkit.Mongo(t), "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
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

// sessionFor signs an account in, as sign-in does, and returns its cookie
// value. A sign-in is proof it's the owner (#107); staleSessionFor isn't.
func sessionFor(t testing.TB, s *store.Store, user string) string {
	t.Helper()
	cookie := staleSessionFor(t, s, user)
	execSQL(t, s, `UPDATE sessions SET reauth_at = now() WHERE token_hash = $1`, hashToken(cookie))
	return cookie
}

// staleSessionFor is a session that hasn't proved it's the owner lately.
func staleSessionFor(t testing.TB, s *store.Store, user string) string {
	t.Helper()
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	cookie := hex.EncodeToString(random)
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 hour')`, hashToken(cookie), user)
	return cookie
}

// signedIn sends every request with this session cookie.
func signedIn(h http.Handler, cookie string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		h.ServeHTTP(w, r)
	})
}

// adminHandler is the app as the test admin sees it, signed in.
func adminHandler(t testing.TB, m *monitor.Manager) http.Handler {
	t.Helper()
	return signedIn(AppHandler(m), sessionFor(t, m.Store, testkit.Admin(t, m.Store.DB)))
}

// execSQL runs a statement against the store's Postgres database.
func execSQL(t testing.TB, s *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := s.DB.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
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

// buyerAdmin makes an account an admin with the AI buyer on (#83).
func buyerAdmin(t testing.TB, s *store.Store, account string) {
	t.Helper()
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, account)
	testkit.EnableBuyer(t, s.DB, account)
}
