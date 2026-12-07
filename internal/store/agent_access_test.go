package store

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

var agentKeyByte byte = 200

// agentKey gives user a key, and returns its id.
func agentKey(t *testing.T, s *Store, user string, now time.Time) string {
	t.Helper()
	agentKeyByte++
	key, err := s.Queries.CreateMCPKey(t.Context(), db.CreateMCPKeyParams{UserID: user, TokenHash: bytes.Repeat([]byte{agentKeyByte}, 32), Hint: "abcd", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	return key.ID
}

// agentGrant lets an app into user's account, and returns the grant's id.
func agentGrant(t *testing.T, s *Store, user string, now time.Time) string {
	t.Helper()
	execSQL(t, s, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at) VALUES ('test-app', 'registered', 'App', '{https://app.example/cb}', now()) ON CONFLICT DO NOTHING`)
	id, err := s.Queries.CreateOAuthGrant(t.Context(), db.CreateOAuthGrantParams{UserID: user, ClientID: "test-app", RedirectHost: "app.example", Scope: "account", Resource: "https://x/mcp", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func openLinkCodes(t *testing.T, s *Store, user string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM telegram_link_codes WHERE user_id = $1 AND used_at IS NULL`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The browser makes a link code only with proof from the last minutes (#158).
func TestBrowserLinkCodeNeedsProof(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	session := addSession(t, s, user, 1)
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, session, now); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("a code without proof: %v", err)
	}
	if err := s.Reauthenticated(t.Context(), user, session, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, session, now.Add(time.Minute)); err != nil {
		t.Fatalf("a code with proof: %v", err)
	}
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, session, now.Add(ReauthWindow+time.Second)); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("a code after the proof ran out: %v", err)
	}
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, nil, now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("a code without a session: %v", err)
	}
}

// An agent makes a link code only while its key or app still works (#158).
func TestAgentLinkCodeNeedsWorkingAccess(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	other := newAccount(t, s, "ander@voorbeeld.nl", "old password 123", i18n.NL)
	key, grant := agentKey(t, s, user, now), agentGrant(t, s, user, now)
	othersKey := agentKey(t, s, other, now)
	for name, cred := range map[string]AgentCred{"key": {KeyID: key}, "app": {GrantID: grant}} {
		if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, cred, now); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for name, cred := range map[string]AgentCred{"none": {}, "both": {KeyID: key, GrantID: grant}, "another's key": {KeyID: othersKey}} {
		if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, cred, now); !errors.Is(err, ErrAgentAccessEnded) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A revoke ends the key and the codes it made; the agent makes no new one.
	if found, err := s.RevokeMCPKey(t.Context(), user, key, now); err != nil || !found {
		t.Fatalf("revoke: %v %v", found, err)
	}
	if n := openLinkCodes(t, s, user); n != 0 {
		t.Errorf("%d link codes left after the key's revoke", n)
	}
	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{KeyID: key}, now); !errors.Is(err, ErrAgentAccessEnded) {
		t.Errorf("a revoked key: %v", err)
	}
	if found, err := s.RevokeMCPKey(t.Context(), user, key, now); err != nil || found {
		t.Errorf("revoke twice: %v %v", found, err)
	}

	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{GrantID: grant}, now); err != nil {
		t.Fatal(err)
	}
	if found, err := s.RevokeOAuthGrant(t.Context(), user, grant, now); err != nil || !found {
		t.Fatalf("app revoke: %v %v", found, err)
	}
	if n := openLinkCodes(t, s, user); n != 0 {
		t.Errorf("%d link codes left after the app's revoke", n)
	}
	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{GrantID: grant}, now); !errors.Is(err, ErrAgentAccessEnded) {
		t.Errorf("a revoked app: %v", err)
	}

	// A dropped grant (a reused token) too.
	grant = agentGrant(t, s, user, now)
	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{GrantID: grant}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DropOAuthGrant(t.Context(), grant, now); err != nil {
		t.Fatal(err)
	}
	if n := openLinkCodes(t, s, user); n != 0 {
		t.Errorf("%d link codes left after the dropped grant", n)
	}
	if err := s.DropOAuthGrant(t.Context(), grant, now); err != nil {
		t.Errorf("a grant dropped twice: %v", err)
	}

	// A blocked account's key makes nothing.
	key = agentKey(t, s, user, now)
	execSQL(t, s, `UPDATE users SET blocked_at = now() WHERE id = $1`, user)
	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{KeyID: key}, now); !errors.Is(err, ErrAgentAccessEnded) {
		t.Errorf("a blocked account's key: %v", err)
	}
}

// A clean-up that runs while an agent asks for a code: either it ends the
// code, or the agent makes none. No code is left either way.
func TestAgentLinkCodeRacesACleanUp(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	for i := range 10 {
		key := agentKey(t, s, user, now)
		done := make(chan error, 1)
		go func() {
			_, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{KeyID: key}, now)
			done <- err
		}()
		next := nextSession(byte(10+i), now)
		if err := s.EndSessions(t.Context(), user, mine, next, now); err != nil {
			t.Fatal(err)
		}
		mine = next.Hash
		if err := <-done; err != nil && !errors.Is(err, ErrAgentAccessEnded) {
			t.Fatal(err)
		}
		if n := openLinkCodes(t, s, user); n != 0 {
			t.Fatalf("round %d: %d link codes outlived the clean-up", i, n)
		}
	}
}

// A revoke that runs while the agent asks for a code: no code outlives it.
func TestAgentLinkCodeRacesARevoke(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	for i := range 8 {
		key, grant := agentKey(t, s, user, now), agentGrant(t, s, user, now)
		cred, revoke := AgentCred{KeyID: key}, func() error { _, err := s.RevokeMCPKey(t.Context(), user, key, now); return err }
		if i%2 == 1 {
			cred, revoke = AgentCred{GrantID: grant}, func() error { return s.DropOAuthGrant(t.Context(), grant, now) }
		}
		done := make(chan error, 1)
		go func() {
			_, _, err := s.NewTelegramCodeForAgent(t.Context(), user, cred, now)
			done <- err
		}()
		if err := revoke(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil && !errors.Is(err, ErrAgentAccessEnded) {
			t.Fatal(err)
		}
		if n := openLinkCodes(t, s, user); n != 0 {
			t.Fatalf("round %d: %d link codes outlived the revoke", i, n)
		}
		execSQL(t, s, `DELETE FROM telegram_link_codes WHERE user_id = $1`, user)
	}
}
