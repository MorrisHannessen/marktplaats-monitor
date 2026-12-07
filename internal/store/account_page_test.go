package store

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/testkit"
)

// emailsTo returns the kind and text of every email in the outbox to address.
func emailsTo(t *testing.T, s *Store, address string) (kinds, texts []string) {
	t.Helper()
	rows, err := s.DB.Query(t.Context(), `SELECT kind, text_body FROM emails WHERE address = $1 ORDER BY created_at, id`, address)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, text string
		if err := rows.Scan(&kind, &text); err != nil {
			t.Fatal(err)
		}
		kinds, texts = append(kinds, kind), append(texts, text)
	}
	return kinds, texts
}

func sessionsOf(t *testing.T, s *Store, user string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE user_id = $1`, user).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func addSession(t *testing.T, s *Store, user string, b byte) []byte {
	t.Helper()
	hash := bytes.Repeat([]byte{b}, 32)
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, hash, user)
	return hash
}

// nextSession is the session an action starts for this browser.
func nextSession(b byte, now time.Time) NewSession {
	return NewSession{Hash: bytes.Repeat([]byte{b}, 32), CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
}

// lastText is the text of the newest email to address.
func lastText(t *testing.T, s *Store, address string) string {
	t.Helper()
	_, texts := emailsTo(t, s, address)
	if len(texts) == 0 {
		t.Fatalf("no email to %s", address)
	}
	return texts[len(texts)-1]
}

// confirmChange asks for a change to address and confirms it, and returns
// the undo link the old address got.
func confirmChange(t *testing.T, s *Store, user string, session []byte, from, to string, now time.Time) string {
	t.Helper()
	if _, err := s.RequestEmailChange(t.Context(), user, session, to, testSite, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmEmailChange(t.Context(), linkToken.FindStringSubmatch(lastText(t, s, to))[1], testSite, now); err != nil {
		t.Fatal(err)
	}
	return linkToken.FindStringSubmatch(lastText(t, s, from))[1]
}

func TestAccountDetails(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	addSession(t, s, user, 2)
	addSession(t, s, user, 3)
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() - interval '1 minute')`, bytes.Repeat([]byte{4}, 32), user)
	details, err := s.AccountDetails(t.Context(), user, mine, now)
	if err != nil || details.Email != "ik@voorbeeld.nl" || details.Role != RoleUser || details.OtherSessions != 2 || details.PendingEmail != nil || details.CreatedAt.IsZero() {
		t.Fatalf("%+v %v, want 2 other working sessions and nothing pending", details, err)
	}
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	details, _ = s.AccountDetails(t.Context(), user, mine, now)
	if details.PendingEmail == nil || details.PendingEmail.Email != "nieuw@voorbeeld.nl" || details.PendingEmail.ExpiresAt.Sub(now.Add(24*time.Hour)).Abs() > time.Millisecond {
		t.Fatalf("pending %+v", details.PendingEmail)
	}
}

func TestChangePasswordEndsSessionsAndResets(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	addSession(t, s, user, 2)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.CheckPassword(t.Context(), user, "wrong password 1"); ok || err != nil {
		t.Fatalf("a wrong password: %v %v", ok, err)
	}
	if ok, err := s.CheckPassword(t.Context(), user, "old password 123"); !ok || err != nil {
		t.Fatalf("the right password: %v %v", ok, err)
	}
	password, _ := HashNewPassword("new password 456")
	next := nextSession(9, now)
	// A session a reset ended meanwhile can't change the password.
	if err := s.ChangePassword(t.Context(), user, bytes.Repeat([]byte{8}, 32), password, next, testSite, now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("an ended session: %v", err)
	}
	if err := s.ChangePassword(t.Context(), user, mine, password, next, testSite, now); err != nil {
		t.Fatal(err)
	}
	if sessionsOf(t, s, user) != 1 {
		t.Error("want only this browser's new session")
	}
	if _, err := s.Queries.GetSession(t.Context(), next.Hash); err != nil {
		t.Errorf("the new session: %v", err)
	}
	if details, _ := s.AccountDetails(t.Context(), user, next.Hash, now); details.PendingEmail != nil {
		t.Errorf("the waiting address %+v survived the new password", details.PendingEmail)
	}
	if ok, _ := s.CheckPassword(t.Context(), user, "new password 456"); !ok {
		t.Error("the new password doesn't work")
	}
	var links int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM password_resets WHERE user_id = $1`, user).Scan(&links); err != nil || links != 0 {
		t.Errorf("%d reset links left (%v)", links, err)
	}
	kinds, texts := emailsTo(t, s, "ik@voorbeeld.nl")
	if len(kinds) != 2 || kinds[1] != string(mail.KindPasswordChanged) || !strings.Contains(texts[1], "Je andere browsers zijn uitgelogd.") || texts[0] != "" {
		t.Fatalf("emails %v %q: want the reset email cancelled and the changed email for the page", kinds, texts)
	}
}

func TestEndSessionsNeedsAWorkingSession(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	addSession(t, s, user, 2)
	// A stolen cookie whose session a reset ended can't start a new one.
	if err := s.EndSessions(t.Context(), user, bytes.Repeat([]byte{3}, 32), nextSession(9, now), now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("an ended session: %v", err)
	}
	if sessionsOf(t, s, user) != 2 {
		t.Fatal("an ended session signed the others out")
	}
	next := nextSession(9, now)
	if err := s.EndSessions(t.Context(), user, mine, next, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Queries.GetSession(t.Context(), next.Hash); err != nil || sessionsOf(t, s, user) != 1 {
		t.Fatalf("want only this browser's new session (%v)", err)
	}
}

func TestEmailChangeAndUndo(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	newAccount(t, s, "bezet@voorbeeld.nl", "old password 123", i18n.NL)
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "IK@voorbeeld.nl", testSite, now); !errors.Is(err, ErrSameEmail) {
		t.Fatalf("the same address: %v", err)
	}
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "geen adres", testSite, now); err == nil {
		t.Fatal("an invalid address was accepted")
	}
	// An address another account has gets a link like any other: whoever reads
	// that inbox finds out when they click.
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "bezet@voorbeeld.nl", testSite, now); err != nil {
		t.Fatalf("a taken address: %v", err)
	}
	pending, err := s.RequestEmailChange(t.Context(), user, mine, "nieuw@voorbeeld.nl", testSite, now.Add(time.Minute))
	if err != nil || pending.Email != "nieuw@voorbeeld.nl" {
		t.Fatalf("%+v %v", pending, err)
	}
	if _, err := s.ResendEmailChange(t.Context(), user, mine, testSite, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("resend: %v", err)
	}
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "nog@voorbeeld.nl", testSite, now.Add(3*time.Minute)); !errors.Is(err, ErrEmailChangeLimit) {
		t.Fatalf("the fourth in an hour: %v", err)
	}
	_, texts := emailsTo(t, s, "nieuw@voorbeeld.nl")
	if len(texts) != 2 || texts[0] != "" {
		t.Fatalf("emails to the new address %q: want the first emptied by the resend", texts)
	}
	token := linkToken.FindStringSubmatch(texts[1])
	if token == nil || !strings.Contains(texts[1], testSite+"/e-mail-bevestigen#t=") {
		t.Fatalf("no confirm link in %q", texts[1])
	}
	link, err := s.CheckEmailLink(t.Context(), token[1], false, now)
	if err != nil || link.From != "ik@voorbeeld.nl" || link.To != "nieuw@voorbeeld.nl" {
		t.Fatalf("check: %+v %v", link, err)
	}
	if _, err := s.CheckEmailLink(t.Context(), token[1], false, now.Add(25*time.Hour)); !errors.Is(err, ErrEmailLinkInvalid) {
		t.Fatalf("after 24 hours: %v", err)
	}
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	email, err := s.ConfirmEmailChange(t.Context(), token[1], testSite, now.Add(5*time.Minute))
	if err != nil || email != "nieuw@voorbeeld.nl" {
		t.Fatalf("confirm: %q %v", email, err)
	}
	if _, err := s.ConfirmEmailChange(t.Context(), token[1], testSite, now.Add(5*time.Minute)); !errors.Is(err, ErrEmailLinkInvalid) {
		t.Fatalf("a used link: %v", err)
	}
	var links int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM password_resets WHERE user_id = $1`, user).Scan(&links); err != nil || links != 0 {
		t.Errorf("reset links sent to the old address are left: %d (%v)", links, err)
	}
	kinds, oldTexts := emailsTo(t, s, "ik@voorbeeld.nl")
	last := oldTexts[len(oldTexts)-1]
	if kinds[len(kinds)-1] != string(mail.KindEmailChanged) || !strings.Contains(last, "gewijzigd naar nieuw@voorbeeld.nl") || !strings.Contains(last, "/e-mail-terugzetten#t=") {
		t.Fatalf("email to the old address %v %q", kinds, last)
	}
	undo := linkToken.FindStringSubmatch(last)[1]
	// The old address waits for its undo: nobody else may sign up with it.
	if _, err := s.CreateAccount("IK@voorbeeld.nl", "old password 123", i18n.NL); !errors.Is(err, ErrAccountExists) {
		t.Fatalf("sign-up with an address an undo link holds: %v", err)
	}

	// A second change, and its undo first, as whoever made both changes would:
	// the first undo link still works, and wins.
	addSession(t, s, user, 7)
	second := confirmChange(t, s, user, mine, "nieuw@voorbeeld.nl", "derde@voorbeeld.nl", now.Add(2*time.Hour))
	email, reset, err := s.UndoEmailChange(t.Context(), second, now.Add(3*time.Hour))
	if err != nil || email != "nieuw@voorbeeld.nl" || reset == "" {
		t.Fatalf("the second undo: %q %q %v", email, reset, err)
	}
	if _, ok := s.CheckSignIn("nieuw@voorbeeld.nl", "old password 123"); ok {
		t.Error("the password still works after an undo")
	}
	back, err := s.CheckEmailLink(t.Context(), undo, true, now.Add(3*time.Hour))
	if err != nil || back.From != "nieuw@voorbeeld.nl" || back.To != "ik@voorbeeld.nl" {
		t.Fatalf("undo check: %+v %v", back, err)
	}
	email, reset, err = s.UndoEmailChange(t.Context(), undo, now.Add(3*time.Hour))
	if err != nil || email != "ik@voorbeeld.nl" || reset == "" {
		t.Fatalf("undo: %q %q %v", email, reset, err)
	}
	if sessionsOf(t, s, user) != 0 {
		t.Error("sessions left after the undo")
	}
	if got, err := s.CheckReset(t.Context(), reset, now.Add(3*time.Hour)); err != nil || got != "ik@voorbeeld.nl" {
		t.Fatalf("the undo's reset link: %q %v", got, err)
	}
	for _, link := range []string{undo, second} {
		if _, _, err := s.UndoEmailChange(t.Context(), link, now.Add(3*time.Hour)); !errors.Is(err, ErrUndoLinkInvalid) {
			t.Fatalf("an undo after the first: %v", err)
		}
	}
}

func TestUndoAfterTheOldestUndoEndsTheNewer(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	first := confirmChange(t, s, user, mine, "ik@voorbeeld.nl", "nieuw@voorbeeld.nl", now)
	second := confirmChange(t, s, user, mine, "nieuw@voorbeeld.nl", "derde@voorbeeld.nl", now.Add(time.Hour))
	if _, _, err := s.UndoEmailChange(t.Context(), first, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// The owner took the account back: the later change's link is gone.
	if _, _, err := s.UndoEmailChange(t.Context(), second, now.Add(2*time.Hour)); !errors.Is(err, ErrUndoLinkInvalid) {
		t.Fatalf("the newer undo after the oldest: %v", err)
	}
	// The undo's address is free again, for whoever.
	if _, err := s.CreateAccount("nieuw@voorbeeld.nl", "old password 123", i18n.NL); err != nil {
		t.Fatalf("sign-up after the undo: %v", err)
	}
}

func TestConfirmRefusesAnAddressTakenMeanwhile(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	_, texts := emailsTo(t, s, "nieuw@voorbeeld.nl")
	newAccount(t, s, "nieuw@voorbeeld.nl", "old password 123", i18n.NL)
	if _, err := s.ConfirmEmailChange(t.Context(), linkToken.FindStringSubmatch(texts[0])[1], testSite, now); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("confirm: %v, want the address taken", err)
	}
	// Nor may an account take an address another account's undo link holds.
	other := newAccount(t, s, "oud@voorbeeld.nl", "old password 123", i18n.NL)
	confirmChange(t, s, other, addSession(t, s, other, 2), "oud@voorbeeld.nl", "elders@voorbeeld.nl", now)
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "oud@voorbeeld.nl", testSite, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmEmailChange(t.Context(), linkToken.FindStringSubmatch(lastText(t, s, "oud@voorbeeld.nl"))[1], testSite, now.Add(time.Hour)); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("confirm to a held address: %v", err)
	}
}

func TestResetEndsAWaitingEmailChange(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, s, user, 1)
	if _, err := s.RequestEmailChange(t.Context(), user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	change := linkToken.FindStringSubmatch(lastText(t, s, "nieuw@voorbeeld.nl"))[1]
	token, _, _, err := ServerReset(t.Context(), s.DB, "ik@voorbeeld.nl", false, now)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := HashNewPassword("new password 456")
	if _, _, err := s.ConfirmReset(t.Context(), token, password, testSite, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmEmailChange(t.Context(), change, testSite, now); !errors.Is(err, ErrEmailLinkInvalid) {
		t.Fatalf("a change link after a reset: %v", err)
	}
}

func TestDeleteAccount(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin := testkit.Admin(t, s.DB)
	if _, err := s.DeleteAccount(t.Context(), admin, addSession(t, s, admin, 4), testSite, now); !errors.Is(err, ErrAdminOnServer) {
		t.Fatalf("an admin: %v", err)
	}
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	watch, err := s.CreateWatch(t.Context(), s.Queries, manualTestConfig(), user)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE watches SET enabled = true WHERE id = $1`, watch)
	execSQL(t, s, `INSERT INTO search_jobs (user_id, query) VALUES ($1, 'ps5')`, user)
	session := addSession(t, s, user, 5)
	if _, err := s.RequestEmailChange(t.Context(), user, session, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	code, _, err := s.NewTelegramCode(t.Context(), user, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteAccount(t.Context(), user, bytes.Repeat([]byte{8}, 32), testSite, now); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("delete from an ended session: %v", err)
	}
	email, err := s.DeleteAccount(t.Context(), user, session, testSite, now)
	if err != nil || email != "ik@voorbeeld.nl" {
		t.Fatalf("delete: %q %v", email, err)
	}
	var deletedAt, archivedAt time.Time
	var enabled bool
	if err := s.DB.QueryRow(t.Context(), `SELECT u.deleted_at, w.archived_at, w.enabled FROM users u JOIN watches w ON w.user_id = u.id WHERE u.id = $1`, user).Scan(&deletedAt, &archivedAt, &enabled); err != nil {
		t.Fatal(err)
	}
	if !deletedAt.Equal(archivedAt) || enabled {
		t.Fatalf("deleted %v, product archived %v and enabled %v: want the same time, stopped", deletedAt, archivedAt, enabled)
	}
	var status string
	if err := s.DB.QueryRow(t.Context(), `SELECT status FROM search_jobs WHERE user_id = $1`, user).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("price check %q (%v)", status, err)
	}
	if sessionsOf(t, s, user) != 0 {
		t.Error("sessions left")
	}
	var tokens int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM email_tokens WHERE user_id = $1 AND expires_at > now()`, user).Scan(&tokens); err != nil || tokens != 0 {
		t.Errorf("%d change links still work (%v)", tokens, err)
	}
	if linked, err := s.LinkTelegramChat(t.Context(), 0, code, 555, "Sam", now); err != nil || linked.Linked {
		t.Errorf("a deleted account's Telegram code linked a chat: %+v %v", linked, err)
	}
	kinds, texts := emailsTo(t, s, "ik@voorbeeld.nl")
	if len(kinds) != 1 || kinds[0] != string(mail.KindAccountDeleted) || !strings.Contains(texts[0], testSite+"/inloggen") {
		t.Fatalf("emails %v %q", kinds, texts)
	}
	if _, wait := emailsTo(t, s, "nieuw@voorbeeld.nl"); wait[0] != "" {
		t.Error("the waiting change email wasn't cancelled")
	}
	// A session that slipped in still doesn't sign in, and sign-in says the
	// account is deleted only to the right password.
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, session, user)
	if _, err := s.Queries.GetSession(t.Context(), session); err == nil {
		t.Error("a deleted account's session works")
	}
	if in, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123"); !ok || in.DeletedAt == nil {
		t.Errorf("sign-in %+v %v, want it to know the account is deleted", in, ok)
	}
	if made, err := s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{6}, 32), UserID: user, PasswordHash: mustHash(t, s, user), CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil || made != 0 {
		t.Errorf("a session for a deleted account: %d %v", made, err)
	}
	if _, err := MakeAdmin(t.Context(), s.DB, "ik@voorbeeld.nl"); err == nil {
		t.Error("make-admin made a deleted account an admin")
	}
	// The reset form still sends a deleted normal account its link.
	if _, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil || outcome != ResetSent {
		t.Fatalf("reset for a deleted account: %q %v", outcome, err)
	}
}

func TestUndoWorksAfterADelete(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	session := addSession(t, s, user, 1)
	undo := confirmChange(t, s, user, session, "ik@voorbeeld.nl", "nieuw@voorbeeld.nl", now)
	if _, err := s.DeleteAccount(t.Context(), user, session, testSite, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Whoever changed the address and deleted the account can't keep the
	// owner out: the undo still works, and a reset then a restore follow.
	email, reset, err := s.UndoEmailChange(t.Context(), undo, now.Add(time.Hour))
	if err != nil || email != "ik@voorbeeld.nl" || reset == "" {
		t.Fatalf("undo of a deleted account: %q %q %v", email, reset, err)
	}
	var deleted bool
	if err := s.DB.QueryRow(t.Context(), `SELECT deleted_at IS NOT NULL FROM users WHERE id = $1`, user).Scan(&deleted); err != nil || !deleted {
		t.Fatalf("deleted %v (%v): the account stays deleted until a sign-in restores it", deleted, err)
	}
	if got, err := s.CheckReset(t.Context(), reset, now.Add(time.Hour)); err != nil || got != "ik@voorbeeld.nl" {
		t.Fatalf("the reset link: %q %v", got, err)
	}
	// The email to the old address waits as long as its link works.
	var expires time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT expires_at FROM emails WHERE kind = 'email_changed'`).Scan(&expires); err != nil || expires.Sub(now.Add(7*24*time.Hour)).Abs() > time.Millisecond {
		t.Fatalf("the undo email expires %v (%v), want in 7 days", expires, err)
	}
}

func mustHash(t *testing.T, s *Store, user string) []byte {
	t.Helper()
	u, err := s.Queries.UserByID(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	return u.PasswordHash
}
