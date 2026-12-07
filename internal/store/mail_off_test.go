package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// withMailOff is s with email switched off (MAIL_ENABLED=false), on the same
// databases.
func withMailOff(s *Store) *Store {
	off := *s
	off.MailOff = true
	return &off
}

// rowsIn counts the rows of a table, or those matching where.
func rowsIn(t *testing.T, s *Store, table, where string, args ...any) int {
	t.Helper()
	query := `SELECT count(*) FROM ` + table
	if where != "" {
		query += ` WHERE ` + where
	}
	var n int
	if err := s.DB.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// While email is off, the actions whose email only tells what happened go
// ahead and queue nothing: the "changed" emails after a password change on the
// page and after a reset link, the one after an address change, a delete by
// the owner and by an admin, and a restore.
func TestMailOffQueuesNoEmail(t *testing.T) {
	on := testStore(t)
	ctx, now := t.Context(), time.Now()
	user := newAccount(t, on, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	other := newAccount(t, on, "ander@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, on, user, 1)
	// A change link sent while email was still on: it keeps working.
	if _, err := on.RequestEmailChange(ctx, user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	change := tokenIn(t, lastText(t, on, "nieuw@voorbeeld.nl"))
	execSQL(t, on, `DELETE FROM emails`)

	s := withMailOff(on)
	if email, err := s.ConfirmEmailChange(ctx, change, testSite, now); err != nil || email != "nieuw@voorbeeld.nl" {
		t.Fatalf("confirm the change: %q %v", email, err)
	}
	password, _ := HashNewPassword("new password 456")
	next := nextSession(2, now)
	if err := s.ChangePassword(ctx, user, mine, password, next, testSite, now); err != nil {
		t.Fatalf("change the password: %v", err)
	}
	// reset-password prints a link and emails nothing; using it emails nothing
	// either while email is off.
	token, _, _, err := ServerReset(ctx, s.DB, "nieuw@voorbeeld.nl", false, now)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := HashNewPassword("third password 789")
	if id, _, err := s.ConfirmReset(ctx, token, again, testSite, now); err != nil || id != user {
		t.Fatalf("the printed link: %q %v", id, err)
	}
	if id, ok := s.CheckAccount("nieuw@voorbeeld.nl", "third password 789"); !ok || id != user {
		t.Fatal("the reset didn't set the password")
	}
	if _, err := s.DeleteAccount(ctx, user, addSession(t, s, user, 3), testSite, now); err != nil {
		t.Fatalf("delete: %v", err)
	}
	err = s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		deleted, err := LockDeletedAccount(ctx, q, user, time.Now())
		if err != nil {
			return err
		}
		return s.FinishRestore(ctx, q, deleted.Account, testSite, now)
	})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	admin, adminSession := signedInAdmin(t, s)
	if err := s.AdminAction(ctx, admin, adminSession, other, AdminDelete, testSite, now); err != nil {
		t.Fatalf("delete by an admin: %v", err)
	}
	// The actions happened, without a single email.
	if rowsIn(t, s, "users", "id = $1 AND email = 'nieuw@voorbeeld.nl' AND deleted_at IS NULL", user) != 1 {
		t.Error("the address change or the restore didn't happen")
	}
	if rowsIn(t, s, "users", "id = $1 AND deleted_at IS NOT NULL", other) != 1 {
		t.Error("the admin's delete didn't happen")
	}
	if n := rowsIn(t, s, "emails", ""); n != 0 {
		t.Fatalf("%d emails queued while email is off", n)
	}
	// With email on again, the same store queues as before.
	if _, err := on.DeleteAccount(ctx, user, addSession(t, on, user, 4), testSite, now); err != nil {
		t.Fatal(err)
	}
	if n := rowsIn(t, on, "emails", "user_id = $1 AND kind = 'account_deleted'", user); n != 1 {
		t.Fatalf("%d delete emails with email on, want 1", n)
	}
}

// What is for its email refuses with ErrMailOff and leaves nothing behind: no
// reset link (the form or the admin page), no change link, no pending sign-up,
// for a free and a taken address alike.
func TestMailOffRefusesWhatIsForItsEmail(t *testing.T) {
	on := testStore(t)
	ctx, now := t.Context(), time.Now()
	user := newAccount(t, on, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	mine := addSession(t, on, user, 1)
	// An address that waits since email was on.
	if _, err := on.RequestEmailChange(ctx, user, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, on, `DELETE FROM emails`)
	s := withMailOff(on)

	if _, _, err := s.RequestReset(ctx, "ik@voorbeeld.nl", testSite, now); !errors.Is(err, ErrMailOff) {
		t.Errorf("the reset form: %v", err)
	}
	admin, adminSession := signedInAdmin(t, s)
	if err := s.AdminAction(ctx, admin, adminSession, user, AdminReset, testSite, now); !errors.Is(err, ErrMailOff) {
		t.Errorf("the admin's reset link: %v", err)
	}
	if _, err := s.RequestEmailChange(ctx, user, mine, "ander@voorbeeld.nl", testSite, now); !errors.Is(err, ErrMailOff) {
		t.Errorf("an email change: %v", err)
	}
	if _, err := s.ResendEmailChange(ctx, user, mine, testSite, now.Add(time.Minute)); !errors.Is(err, ErrMailOff) {
		t.Errorf("sending the change again: %v", err)
	}
	password, _ := HashNewPassword("long enough pw")
	for _, email := range []string{"vrij@voorbeeld.nl", "ik@voorbeeld.nl"} {
		if _, err := s.StartSignup(ctx, SignupStart{Email: email, Password: password, Lang: i18n.NL}, testSite, now); !errors.Is(err, ErrMailOff) {
			t.Errorf("sign-up with a code for %s: %v", email, err)
		}
	}
	for _, table := range []string{"emails", "password_resets", "pending_signups"} {
		if n := rowsIn(t, s, table, ""); n != 0 {
			t.Errorf("%d rows in %s", n, table)
		}
	}
	// The refused resend left the waiting address as it was, and cancelling
	// it still works.
	details, err := s.AccountDetails(ctx, user, mine, now)
	if err != nil || details.PendingEmail == nil || details.PendingEmail.Email != "nieuw@voorbeeld.nl" {
		t.Fatalf("after the refused resend: %+v %v", details.PendingEmail, err)
	}
	if err := s.CancelEmailChange(ctx, user, mine, now); err != nil {
		t.Fatal(err)
	}
	if details, err = s.AccountDetails(ctx, user, mine, now); err != nil || details.PendingEmail != nil {
		t.Fatalf("after cancel: %+v %v", details.PendingEmail, err)
	}
}

// While email is off, sign-up makes the account at once, signed in, as a
// confirmed sign-up does; a taken address is ErrAccountExists, whatever state
// its account is in.
func TestSignupWithoutEmail(t *testing.T) {
	on := testStore(t)
	ctx, now := t.Context(), time.Now()
	password, _ := HashNewPassword("long enough pw")
	in := SignupStart{Email: " nieuw@voorbeeld.nl ", Password: password, Lang: i18n.EN, Prompt: "PS5 Slim tot 300", MCP: true}
	if _, err := on.SignupWithoutEmail(ctx, in, nextSession(1, now), now); err == nil {
		t.Fatal("made an account without a code while email is on")
	}
	// A sign-up that waits for its code since email was on.
	if _, err := on.StartSignup(ctx, SignupStart{Email: "nieuw@voorbeeld.nl", Password: password, Lang: i18n.NL}, testSite, now); err != nil {
		t.Fatal(err)
	}
	if rowsIn(t, on, "emails", "") != 1 {
		t.Fatal("no code email")
	}
	s := withMailOff(on)
	done, err := s.SignupWithoutEmail(ctx, in, nextSession(1, now), now)
	if err != nil || done.User == "" || done.Email != "nieuw@voorbeeld.nl" || done.Prompt != "PS5 Slim tot 300" || !done.MCP {
		t.Fatalf("%+v %v", done, err)
	}
	if rowsIn(t, s, "users", "id = $1 AND role = 'user' AND language = 'en' AND last_sign_in_at IS NOT NULL", done.User) != 1 {
		t.Error("not a normal account in the request's language, signed in")
	}
	if rowsIn(t, s, "sessions", "user_id = $1 AND token_hash = $2", done.User, nextSession(1, now).Hash) != 1 {
		t.Error("no session for this browser")
	}
	if id, ok := s.CheckAccount("nieuw@voorbeeld.nl", "long enough pw"); !ok || id != done.User {
		t.Error("can't sign in with the password")
	}
	// The waiting sign-up went, and its code email with it.
	if rowsIn(t, s, "pending_signups", "") != 0 || rowsIn(t, s, "emails", "") != 0 {
		t.Error("the waiting sign-up or its email stayed")
	}

	// Taken: the same address in other letters, a blocked account, a deleted
	// one, and an address another account's undo link holds.
	blocked := newAccount(t, s, "geblokkeerd@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET blocked_at = now() WHERE id = $1`, blocked)
	deleted := newAccount(t, s, "verwijderd@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted)
	mover := newAccount(t, on, "oud@voorbeeld.nl", "old password 123", i18n.NL)
	confirmChange(t, on, mover, addSession(t, on, mover, 5), "oud@voorbeeld.nl", "verhuisd@voorbeeld.nl", now)
	for _, email := range []string{"NIEUW@voorbeeld.nl", "geblokkeerd@voorbeeld.nl", "verwijderd@voorbeeld.nl", "oud@voorbeeld.nl"} {
		if _, err := s.SignupWithoutEmail(ctx, SignupStart{Email: email, Password: password, Lang: i18n.NL}, nextSession(2, now), now); !errors.Is(err, ErrAccountExists) {
			t.Errorf("%s: %v", email, err)
		}
	}
	if rowsIn(t, s, "sessions", "token_hash = $1", nextSession(2, now).Hash) != 0 {
		t.Error("a refused sign-up left a session")
	}
}

// Sign-up with a code is refused while email is off even where no email would
// go anyway: the owner of a taken address got "Je hebt al een account" today,
// so a new sign-up or a resend for it queues none. Nothing changes: no new
// sign-up replaces the waiting one, and its code isn't renewed.
func TestMailOffRefusesSignupWithoutQueueing(t *testing.T) {
	on := testStore(t)
	ctx, now := t.Context(), time.Now()
	newAccount(t, on, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	password, _ := HashNewPassword("long enough pw")
	in := SignupStart{Email: "ik@voorbeeld.nl", Password: password, Lang: i18n.NL}
	ticket, err := on.StartSignup(ctx, in, testSite, now)
	if err != nil {
		t.Fatal(err)
	}
	if rowsIn(t, on, "emails", "kind = 'account_exists'") != 1 {
		t.Fatal("no account_exists email with email on")
	}
	s := withMailOff(on)
	later := now.Add(2 * time.Minute)
	if _, err := s.StartSignup(ctx, in, testSite, later); !errors.Is(err, ErrMailOff) {
		t.Errorf("sign-up again: %v", err)
	}
	if err := s.ResendSignup(ctx, ticket, testSite, testNetwork, later); !errors.Is(err, ErrMailOff) {
		t.Errorf("resend: %v", err)
	}
	if rowsIn(t, s, "pending_signups", "ticket_hash = $1 AND codes_sent = 1 AND last_sent_at = $2", tokenHash(ticket), now) != 1 {
		t.Error("the waiting sign-up was replaced or renewed")
	}
	if rowsIn(t, s, "emails", "") != 1 {
		t.Error("emails changed")
	}
}
