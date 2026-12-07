package store

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// proved is whether session can do what needs proof (#107) at now.
func proved(t *testing.T, s *Store, user string, session []byte, now time.Time) error {
	t.Helper()
	return s.WithReauth(t.Context(), user, session, now, func(*db.Queries, db.LockAccountRow) error { return nil })
}

func TestReauthWindow(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	// An old session (or one of the previous build) has no proof.
	old := addSession(t, s, user, 1)
	if err := proved(t, s, user, old, now); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("an old session: %v", err)
	}
	if state, err := s.ReauthState(t.Context(), user, old, now); err != nil || state.FreshUntil != nil || !state.Password || state.Email != "ik@voorbeeld.nl" {
		t.Fatalf("state %+v %v", state, err)
	}
	if err := s.Reauthenticated(t.Context(), user, old, now); err != nil {
		t.Fatal(err)
	}
	if err := proved(t, s, user, old, now.Add(ReauthWindow-time.Second)); err != nil {
		t.Fatalf("inside the window: %v", err)
	}
	if err := proved(t, s, user, old, now.Add(ReauthWindow)); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("after the window: %v", err)
	}
	// Every sign-in is proof.
	signIn := nextSession(2, now)
	if err := s.Queries.CreateSession(t.Context(), db.CreateSessionParams{TokenHash: signIn.Hash, UserID: &user, CreatedAt: now, ExpiresAt: signIn.ExpiresAt}); err != nil {
		t.Fatal(err)
	}
	if err := proved(t, s, user, signIn.Hash, now.Add(time.Minute)); err != nil {
		t.Fatalf("a new sign-in: %v", err)
	}
	// An ended session proves nothing.
	if err := proved(t, s, user, bytes.Repeat([]byte{7}, 32), now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("an ended session: %v", err)
	}
}

var reauthCode = regexp.MustCompile(`\b(\d{3}) (\d{3})\b`)

func codeIn(t *testing.T, s *Store, address string) string {
	t.Helper()
	m := reauthCode.FindStringSubmatch(lastText(t, s, address))
	if m == nil {
		t.Fatalf("no code in %q", lastText(t, s, address))
	}
	return m[1] + m[2]
}

func TestReauthWithCode(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	session := addSession(t, s, user, 1)
	if err := s.ReauthWithCode(t.Context(), user, session, "123456", now); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("no code sent: %v", err)
	}
	if err := s.SendReauthCode(t.Context(), user, session, now); err != nil {
		t.Fatal(err)
	}
	code := codeIn(t, s, "ik@voorbeeld.nl")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	var tries ErrSignupCodeWrong
	if err := s.ReauthWithCode(t.Context(), user, session, wrong, now); !errors.As(err, &tries) || tries.TriesLeft != AccountCodeTries-1 {
		t.Fatalf("a wrong code: %v", err)
	}
	// A code works for AccountCodeLifetime.
	if err := s.ReauthWithCode(t.Context(), user, session, code[:3]+" "+code[3:], now.Add(AccountCodeLifetime)); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("an expired code: %v", err)
	}
	if err := s.ReauthWithCode(t.Context(), user, session, code[:3]+" "+code[3:], now); err != nil {
		t.Fatalf("the right code: %v", err)
	}
	if err := proved(t, s, user, session, now); err != nil {
		t.Fatalf("after the code: %v", err)
	}
	if err := s.ReauthWithCode(t.Context(), user, session, code, now); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("a used code: %v", err)
	}
	// The codes have their limits: a minute apart, three an hour.
	var wait ErrSignupResendWait
	if err := s.SendReauthCode(t.Context(), user, session, now.Add(30*time.Second)); !errors.As(err, &wait) {
		t.Fatalf("too soon: %v", err)
	}
	if err := s.SendReauthCode(t.Context(), user, session, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.SendReauthCode(t.Context(), user, session, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.SendReauthCode(t.Context(), user, session, now.Add(6*time.Minute)); !errors.Is(err, ErrSignupEmailLimit) {
		t.Fatalf("a fourth in the hour: %v", err)
	}
	// Five wrong tries use the code up.
	later := now.Add(61 * time.Minute)
	if err := s.SendReauthCode(t.Context(), user, session, later); err != nil {
		t.Fatalf("after the hour: %v", err)
	}
	code = codeIn(t, s, "ik@voorbeeld.nl")
	wrong = "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 1; i < AccountCodeTries; i++ {
		if err := s.ReauthWithCode(t.Context(), user, session, wrong, later); !errors.As(err, &tries) {
			t.Fatalf("wrong try %d: %v", i, err)
		}
	}
	if err := s.ReauthWithCode(t.Context(), user, session, wrong, later); !errors.Is(err, ErrSignupUsedUp) {
		t.Fatalf("the last wrong try: %v", err)
	}
	if err := s.ReauthWithCode(t.Context(), user, session, code, later); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("the right code after it was used up: %v", err)
	}
	if err := withMailOff(s).SendReauthCode(t.Context(), user, session, later.Add(time.Hour)); !errors.Is(err, ErrMailOff) {
		t.Fatalf("mail off: %v", err)
	}
}

// unlinkSetup gives the account a key, an app, a linked chat and a link code.
func unlinkSetup(t *testing.T, s *Store, user string, chat int64) {
	t.Helper()
	execSQL(t, s, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at) VALUES ('test-app', 'registered', 'App', '{https://app.example/cb}', now()) ON CONFLICT DO NOTHING`)
	if _, err := s.Queries.CreateOAuthGrant(t.Context(), db.CreateOAuthGrantParams{UserID: user, ClientID: "test-app", RedirectHost: "app.example", Scope: "account", Resource: "https://x/mcp", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Queries.CreateMCPKey(t.Context(), db.CreateMCPKeyParams{UserID: user, TokenHash: bytes.Repeat([]byte{byte(chat)}, 32), Hint: "abcd", CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', now())`, user, chat)
	if _, _, err := s.NewTelegramCode(t.Context(), user, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func checkUnlinked(t *testing.T, s *Store, name, user string) {
	t.Helper()
	var keys, apps, chats, codes int
	if err := s.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM mcp_keys WHERE user_id = $1), (SELECT count(*) FROM oauth_grants WHERE user_id = $1),
		(SELECT count(*) FROM telegram_chats WHERE user_id = $1), (SELECT count(*) FROM telegram_link_codes WHERE user_id = $1 AND used_at IS NULL)`, user).Scan(&keys, &apps, &chats, &codes); err != nil {
		t.Fatal(err)
	}
	if keys+apps+chats+codes != 0 {
		t.Errorf("%s: %d keys, %d apps, %d chats, %d link codes left", name, keys, apps, chats, codes)
	}
}

// A code belongs to its session: another session (a stolen one) can't guess
// it away, replace it or use it, and ending the session ends it.
func TestReauthCodeIsTheSessions(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	stolen := addSession(t, s, user, 2)
	if err := s.SendReauthCode(t.Context(), user, mine, now); err != nil {
		t.Fatal(err)
	}
	code := codeIn(t, s, "ik@voorbeeld.nl")
	for range AccountCodeTries + 1 {
		if err := s.ReauthWithCode(t.Context(), user, stolen, "000000", now); !errors.Is(err, ErrReauthCodeGone) {
			t.Fatalf("another session's guess: %v", err)
		}
	}
	if err := s.ReauthWithCode(t.Context(), user, stolen, code, now); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("my code in another session: %v", err)
	}
	for i := range AccountCodesPerHour {
		if err := s.SendReauthCode(t.Context(), user, stolen, now.Add(time.Duration(i)*2*time.Minute)); err != nil {
			t.Fatalf("the other session's code %d: %v", i, err)
		}
	}
	if err := s.ReauthWithCode(t.Context(), user, mine, code, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("my code after the other session's: %v", err)
	}
	var left int
	execSQL(t, s, `DELETE FROM sessions WHERE token_hash = $1`, stolen)
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM reauth_codes WHERE token_hash = $1`, stolen).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d codes of an ended session (%v)", left, err)
	}
}

func TestCleanUpsEndKeysAppsAndTelegram(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	// The notice goes out in the background, after the commit.
	notices := make(chan UnlinkedChat, 10)
	s.ChatUnlinked = func(_ context.Context, chat UnlinkedChat) { notices <- chat }
	// told is the notices of one clean-up: it waits for want of them, then
	// a moment for one too many.
	told := func(want int) []UnlinkedChat {
		var got []UnlinkedChat
		wait := 5 * time.Second
		for {
			if len(got) >= want {
				wait = 100 * time.Millisecond
			}
			select {
			case chat := <-notices:
				got = append(got, chat)
			case <-time.After(wait):
				return got
			}
		}
	}
	admin, own := signedInAdmin(t, s)
	password, _ := HashNewPassword("new password 456")
	cases := []struct {
		name string
		tell bool
		run  func(user string, session []byte) error
	}{
		{"password", true, func(user string, session []byte) error {
			return s.ChangePassword(t.Context(), user, session, password, nextSession(50, now), testSite, now)
		}},
		{"sessions", true, func(user string, session []byte) error {
			return s.EndSessions(t.Context(), user, session, nextSession(51, now), now)
		}},
		{"reset", true, func(user string, _ []byte) error {
			var email string
			if err := s.DB.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, user).Scan(&email); err != nil {
				return err
			}
			token, _, _, err := ServerReset(t.Context(), s.DB, email, false, now)
			if err != nil {
				return err
			}
			_, _, err = s.ConfirmReset(t.Context(), token, password, testSite, now)
			return err
		}},
		{"undo", true, func(user string, session []byte) error {
			var email string
			if err := s.DB.QueryRow(t.Context(), `SELECT email FROM users WHERE id = $1`, user).Scan(&email); err != nil {
				return err
			}
			undo := confirmChange(t, s, user, session, email, "x"+email, now)
			_, _, err := s.UndoEmailChange(t.Context(), undo, now)
			return err
		}},
		{"admin sign-out", true, func(user string, _ []byte) error {
			return s.AdminAction(t.Context(), admin, own, user, AdminSignOut, testSite, now)
		}},
		{"block", false, func(user string, _ []byte) error {
			return s.AdminAction(t.Context(), admin, own, user, AdminBlock, testSite, now)
		}},
		{"delete", false, func(user string, session []byte) error {
			_, err := s.DeleteAccount(t.Context(), user, session, testSite, now)
			return err
		}},
	}
	for i, tc := range cases {
		user := newAccount(t, s, strings.ReplaceAll(tc.name, " ", "-")+"@voorbeeld.nl", "old password 123", i18n.EN)
		session := addSession(t, s, user, byte(10+i))
		chat := int64(100 + i)
		unlinkSetup(t, s, user, chat)
		if err := tc.run(user, session); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		checkUnlinked(t, s, tc.name, user)
		want := 0
		if tc.tell {
			want = 1
		}
		if got := told(want); len(got) != want || want == 1 && (got[0].ID != chat || got[0].Lang != i18n.EN || !strings.HasSuffix(got[0].Email, "@voorbeeld.nl")) {
			t.Errorf("%s: told %+v", tc.name, got)
		}
	}
	// A chat that blocked the bot goes too, without a notice.
	user := newAccount(t, s, "blocked@voorbeeld.nl", "old password 123", i18n.NL)
	session := addSession(t, s, user, 40)
	unlinkSetup(t, s, user, 140)
	execSQL(t, s, `UPDATE telegram_chats SET blocked_at = now() WHERE user_id = $1`, user)
	if err := s.EndSessions(t.Context(), user, session, nextSession(41, now), now); err != nil {
		t.Fatal(err)
	}
	checkUnlinked(t, s, "blocked chat", user)
	if got := told(0); len(got) != 0 {
		t.Errorf("a blocked chat was told: %+v", got)
	}
}

// A link code asked for by a session that a clean-up ended meanwhile isn't
// made: it would outlive the clean-up.
func TestNoLinkCodeAfterACleanUp(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	stolen := addSession(t, s, user, 1)
	mine := addSession(t, s, user, 2)
	if err := s.Reauthenticated(t.Context(), user, mine, now); err != nil {
		t.Fatal(err)
	}
	if err := s.EndSessions(t.Context(), user, mine, nextSession(3, now), now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, stolen, now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("a code for an ended session: %v", err)
	}
	checkUnlinked(t, s, "after the clean-up", user)
	if _, _, err := s.NewTelegramCodeForSession(t.Context(), user, nextSession(3, now).Hash, now); err != nil {
		t.Fatalf("a code for the session that stayed: %v", err)
	}
}

func TestEndSessionsKeepsTheProof(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	// Signing out elsewhere is no proof: a stolen session stays without.
	stolen := addSession(t, s, user, 1)
	next := nextSession(2, now)
	if err := s.EndSessions(t.Context(), user, stolen, next, now); err != nil {
		t.Fatal(err)
	}
	if err := proved(t, s, user, next.Hash, now); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("after signing out elsewhere: %v", err)
	}
	if err := s.Reauthenticated(t.Context(), user, next.Hash, now); err != nil {
		t.Fatal(err)
	}
	again := nextSession(3, now)
	if err := s.EndSessions(t.Context(), user, next.Hash, again, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := proved(t, s, user, again.Hash, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("the proof didn't carry over: %v", err)
	}
	// Signing out elsewhere buys no more codes, and ends the one sent.
	for i := range AccountCodesPerHour {
		if err := s.SendReauthCode(t.Context(), user, again.Hash, now.Add(time.Duration(i)*2*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	code := codeIn(t, s, "ik@voorbeeld.nl")
	third := nextSession(4, now)
	if err := s.EndSessions(t.Context(), user, again.Hash, third, now.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.SendReauthCode(t.Context(), user, third.Hash, now.Add(9*time.Minute)); !errors.Is(err, ErrSignupEmailLimit) {
		t.Fatalf("a code after signing out elsewhere: %v", err)
	}
	if err := s.ReauthWithCode(t.Context(), user, third.Hash, code, now.Add(9*time.Minute)); !errors.Is(err, ErrReauthCodeGone) {
		t.Fatalf("the old session's code: %v", err)
	}
}

// A key made at the moment of a clean-up either comes before it, and ends,
// or waits for it and finds the session gone: never one that outlives it.
func TestKeyRacingACleanUp(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for i := range 10 {
		user := newAccount(t, s, "race"+string(rune('a'+i))+"@voorbeeld.nl", "old password 123", i18n.NL)
		session := addSession(t, s, user, byte(60+i))
		if err := s.Reauthenticated(t.Context(), user, session, now); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = s.WithReauth(t.Context(), user, session, now, func(q *db.Queries, _ db.LockAccountRow) error {
				_, err := q.CreateMCPKey(t.Context(), db.CreateMCPKeyParams{UserID: user, TokenHash: bytes.Repeat([]byte{byte(160 + i)}, 32), Hint: "abcd", CreatedAt: now})
				return err
			})
		}()
		go func() {
			defer wg.Done()
			if err := s.EndSessions(t.Context(), user, session, nextSession(byte(200+i), now), now); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		checkUnlinked(t, s, "race", user)
	}
}

func TestFirstPasswordNeedsProof(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET password_set = false WHERE id = $1`, user)
	session := addSession(t, s, user, 1)
	password, _ := HashNewPassword("new password 456")
	if err := s.SetFirstPassword(t.Context(), user, session, password, testSite, now); !errors.Is(err, ErrReauthNeeded) {
		t.Fatalf("without proof: %v", err)
	}
	if err := s.SendReauthCode(t.Context(), user, session, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReauthWithCode(t.Context(), user, session, codeIn(t, s, "ik@voorbeeld.nl"), now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFirstPassword(t.Context(), user, session, password, testSite, now); err != nil {
		t.Fatalf("with proof: %v", err)
	}
}
