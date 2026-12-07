package store

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/secrets"
)

func sessionCount(t *testing.T, s *Store, user string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE user_id = $1`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// An account keeps at most 20 sessions; the one signed in longest ago goes
// (#113). A sign-in that makes no session ends none.
func TestSessionsPerAccountAreCapped(t *testing.T) {
	s := testStore(t)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	start := time.Now()
	for i := range 21 {
		at := start.Add(time.Duration(i) * time.Minute)
		if err := s.Queries.CreateSession(t.Context(), db.CreateSessionParams{TokenHash: bytes.Repeat([]byte{byte(i + 1)}, 32), UserID: &user, CreatedAt: at, ExpiresAt: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := sessionCount(t, s, user); n != 20 {
		t.Fatalf("%d sessions", n)
	}
	var oldest int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE token_hash = $1`, bytes.Repeat([]byte{1}, 32)).Scan(&oldest); err != nil || oldest != 0 {
		t.Fatalf("the oldest session stayed: %d %v", oldest, err)
	}
	at := start.Add(time.Hour)
	made, err := s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{99}, 32), UserID: user, PasswordHash: []byte("not the hash"), CreatedAt: at, ExpiresAt: at.Add(time.Hour)})
	if err != nil || made != 0 || sessionCount(t, s, user) != 20 {
		t.Fatalf("a refused sign-in: made %d, %d sessions, %v", made, sessionCount(t, s, user), err)
	}
	var hash []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT password_hash FROM users WHERE id = $1`, user).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	made, err = s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{100}, 32), UserID: user, PasswordHash: hash, CreatedAt: at, ExpiresAt: at.Add(time.Hour)})
	if err != nil || made != 1 || sessionCount(t, s, user) != 20 {
		t.Fatalf("a sign-in: made %d, %d sessions, %v", made, sessionCount(t, s, user), err)
	}
}

// Codes are kept as a MAC with the app key, not a plain hash (#113). A row
// from the previous release (plain SHA-256) still works for one release, and
// a code made before a change of keys works after it.
func TestCodesAreMACed(t *testing.T) {
	s := testStore(t)
	salt := bytes.Repeat([]byte{7}, 32)
	stored, err := s.codeHash(salt, "123456")
	if err != nil {
		t.Fatal(err)
	}
	plain := sha256.Sum256(append(append([]byte{}, salt...), "123456"...))
	if bytes.Equal(stored, plain[:]) {
		t.Fatal("the code is a plain hash")
	}
	for typed, want := range map[string]bool{"123456": true, "123457": false} {
		if ok, err := s.codeMatches(salt, typed, stored); err != nil || ok != want {
			t.Errorf("%s: %v %v", typed, ok, err)
		}
	}
	if ok, _ := s.codeMatches(salt, "123456", plain[:]); !ok {
		t.Error("a row of the previous release no longer works")
	}

	// A change of keys: the old key is the previous one now.
	rotated, err := secrets.New(bytes.Repeat([]byte("n"), 32), bytes.Repeat([]byte("t"), 32))
	if err != nil {
		t.Fatal(err)
	}
	next := *s
	next.Keys = rotated
	if ok, err := next.codeMatches(salt, "123456", stored); err != nil || !ok {
		t.Errorf("a code from before the change of keys: %v %v", ok, err)
	}
	other, _ := secrets.New(bytes.Repeat([]byte("x"), 32), nil)
	next.Keys = other
	if ok, _ := next.codeMatches(salt, "123456", stored); ok {
		t.Error("a code matched under another key")
	}
	next.Keys = nil
	if _, err := next.codeHash(salt, "123456"); !errors.Is(err, secrets.ErrNoKey) {
		t.Errorf("no key: %v", err)
	}
}

// A deleted account can be restored for RestoreWindow (#113).
func TestRestoreWindow(t *testing.T) {
	s := testStore(t)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	deleted := time.Now().Add(-time.Hour)
	execSQL(t, s, `UPDATE users SET deleted_at = $2 WHERE id = $1`, user, deleted)
	for at, want := range map[time.Time]error{deleted.Add(29 * 24 * time.Hour): nil, deleted.Add(RestoreWindow): ErrRestoreExpired, deleted.Add(31 * 24 * time.Hour): ErrRestoreExpired} {
		err := s.InTx(t.Context(), func(q *db.Queries) error {
			_, err := LockDeletedAccount(t.Context(), q, user, at)
			return err
		})
		if !errors.Is(err, want) {
			t.Errorf("%s after: %v", at.Sub(deleted), err)
		}
	}
}

// reset-password -restore opens the window again from now, with the
// account's products, so the restore still finds them (#113).
func TestReopenRestore(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	watch := newWatchOf(t, s, user)
	long := now.Add(-40 * 24 * time.Hour)
	execSQL(t, s, `UPDATE users SET deleted_at = $2 WHERE id = $1`, user, long)
	execSQL(t, s, `UPDATE watches SET archived_at = $2 WHERE id = $1`, watch, long)
	if _, _, reopened, err := ServerReset(t.Context(), s.DB, "ik@voorbeeld.nl", false, now); err != nil || reopened {
		t.Fatalf("without -restore: %v %v", reopened, err)
	}
	token, _, reopened, err := ServerReset(t.Context(), s.DB, "ik@voorbeeld.nl", true, now)
	if err != nil || !reopened || token == "" {
		t.Fatalf("-restore: %v %v", reopened, err)
	}
	// Only the link lets anyone in: the old password stopped working.
	if _, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123"); ok {
		t.Error("the old password still works after -restore")
	}
	err = s.InTx(t.Context(), func(q *db.Queries) error {
		deleted, err := LockDeletedAccount(t.Context(), q, user, now.Add(29*24*time.Hour))
		if err != nil {
			return err
		}
		watches, err := q.WatchesArchivedAt(t.Context(), db.WatchesArchivedAtParams{UserID: &user, ArchivedAt: &deleted.DeletedAt})
		if err == nil && (len(watches) != 1 || watches[0] != watch) {
			t.Errorf("the products a restore finds: %v", watches)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	other := newAccount(t, s, "ander@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, reopened, err := ServerReset(t.Context(), s.DB, "ander@voorbeeld.nl", true, now); err != nil || reopened {
		t.Fatalf("an account that isn't deleted: %v %v %s", reopened, err, other)
	}
	if _, ok := s.CheckSignIn("ander@voorbeeld.nl", "old password 123"); !ok {
		t.Error("-restore changed the password of an account that isn't deleted")
	}
	// A blocked account: signing in couldn't restore it, so -restore refuses.
	blocked := newAccount(t, s, "geblokkeerd@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET deleted_at = $2, blocked_at = $2 WHERE id = $1`, blocked, long)
	if _, _, _, err := ServerReset(t.Context(), s.DB, "geblokkeerd@voorbeeld.nl", true, now); !errors.Is(err, ErrReopenBlocked) {
		t.Errorf("-restore for a blocked account: %v", err)
	}
	if _, ok := s.CheckSignIn("geblokkeerd@voorbeeld.nl", "old password 123"); !ok {
		t.Error("a refused -restore changed the password")
	}
}
