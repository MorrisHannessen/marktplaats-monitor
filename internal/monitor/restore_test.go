package monitor

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
)

func TestRestoreAccountBringsProductsBackPaused(t *testing.T) {
	m := testManager(t)
	s := m.Store
	now := time.Now()
	user, err := s.CreateAccount("ik@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Search.Discovery = "manual"
	var watches []string
	for range 2 {
		id, err := s.CreateWatch(t.Context(), s.Queries, cfg, user)
		if err != nil {
			t.Fatal(err)
		}
		watches = append(watches, id)
	}
	if _, err := s.DB.Exec(t.Context(), `UPDATE watches SET enabled = true WHERE user_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	session := bytes.Repeat([]byte{1}, 32)
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, session, user); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteAccount(t.Context(), user, session, "https://monitor.example", now); err != nil {
		t.Fatal(err)
	}
	// While it was deleted, the account's limit filled up but for one place:
	// one product comes back, the other stays archived.
	for range accountWatchLimit - 1 {
		if _, err := s.CreateWatch(t.Context(), s.Queries, cfg, user); err != nil {
			t.Fatal(err)
		}
	}
	fleet := NewFleet(m)
	back, held, err := fleet.RestoreAccount(t.Context(), user, "https://monitor.example", now)
	if err != nil || back != 1 || held != 1 {
		t.Fatalf("restore: %d back, %d held, %v; want 1 and 1", back, held, err)
	}
	var deleted bool
	var enabled, archived int
	if err := s.DB.QueryRow(t.Context(), `SELECT deleted_at IS NOT NULL, (SELECT count(*) FROM watches WHERE id = ANY($2) AND enabled), (SELECT count(*) FROM watches WHERE id = ANY($2) AND archived_at IS NOT NULL) FROM users WHERE id = $1`, user, watches).Scan(&deleted, &enabled, &archived); err != nil {
		t.Fatal(err)
	}
	if deleted || enabled != 0 || archived != 1 {
		t.Fatalf("deleted %v, %d of the products on, %d archived; want restored, both off, one archived", deleted, enabled, archived)
	}
	var text string
	if err := s.DB.QueryRow(t.Context(), `SELECT text_body FROM emails WHERE user_id = $1 AND kind = 'account_restored'`, user).Scan(&text); err != nil || !strings.Contains(text, "is hersteld") {
		t.Fatalf("restored email %q (%v)", text, err)
	}
	// Restoring an active account does nothing.
	if _, _, err := fleet.RestoreAccount(t.Context(), user, "https://monitor.example", now); err == nil {
		t.Fatal("restored an account that wasn't deleted")
	}
}
