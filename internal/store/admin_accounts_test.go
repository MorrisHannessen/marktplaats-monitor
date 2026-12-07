package store

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/testkit"
)

// adminTarget is a normal account for the admin page's actions, with a
// product that is switched on and due, and one that is paused.
type adminTarget struct {
	id, on, off string
}

func newAdminTarget(t *testing.T, s *Store, email string, lang i18n.Lang) adminTarget {
	t.Helper()
	target := adminTarget{id: newAccount(t, s, email, "old password 123", lang)}
	for _, watch := range []*string{&target.on, &target.off} {
		id, err := s.CreateWatch(t.Context(), s.Queries, manualTestConfig(), target.id)
		if err != nil {
			t.Fatal(err)
		}
		*watch = id
	}
	execSQL(t, s, `UPDATE watches SET enabled = true WHERE id = $1`, target.on)
	return target
}

func adminOf(t *testing.T, s *Store, admin, id string) AdminAccount {
	t.Helper()
	account, err := s.AdminAccount(t.Context(), admin, id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return account
}

// signedInAdmin is the tests' admin and the hash of its session.
func signedInAdmin(t *testing.T, s *Store) (string, []byte) {
	t.Helper()
	admin := testkit.Admin(t, s.DB)
	return admin, addSession(t, s, admin, 9)
}

func TestAdminAccountsList(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin := testkit.Admin(t, s.DB)
	old := newAdminTarget(t, s, "oud@voorbeeld.nl", i18n.NL)
	execSQL(t, s, `UPDATE users SET created_at = now() - interval '1 day' WHERE id = $1`, old.id)
	execSQL(t, s, `UPDATE watches SET archived_at = now(), enabled = false WHERE id = $1`, old.off)
	mine := addSession(t, s, old.id, 1)
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() - interval '1 minute')`, bytes.Repeat([]byte{2}, 32), old.id)
	if _, err := s.RequestEmailChange(t.Context(), old.id, mine, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	english := newAccount(t, s, "new@example.com", "old password 123", i18n.EN)
	execSQL(t, s, `UPDATE users SET blocked_at = now(), deleted_at = now(), created_at = now() + interval '1 minute' WHERE id = $1`, english)
	for _, signup := range []struct {
		email    string
		existing bool
		expires  time.Time
		done     *time.Time
	}{
		{"wacht@voorbeeld.nl", false, now.Add(time.Hour), nil},
		{"oud@voorbeeld.nl", true, now.Add(time.Hour), nil},
		{"klaar@voorbeeld.nl", false, now.Add(time.Hour), &now},
		{"verlopen@voorbeeld.nl", false, now.Add(-time.Minute), nil},
	} {
		execSQL(t, s, `INSERT INTO pending_signups (email, existing, ticket_hash, salt, password_hash, code_hash, link_hash, language,
			first_sent_at, last_sent_at, created_at, expires_at, done_at)
			VALUES ($1, $2, $3, '\x00', '\x00', $4, $5, 'nl', $6, $6, $6, $7, $8)`,
			signup.email, signup.existing, tokenHash("t"+signup.email), tokenHash("c"+signup.email), tokenHash("l"+signup.email), now, signup.expires, signup.done)
	}

	got, err := s.AdminAccounts(t.Context(), admin, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Accounts) != 3 || got.Accounts[0].ID != english || got.Accounts[2].ID != old.id {
		t.Fatalf("accounts %+v: want the English one, the admin and the old one, newest first", got.Accounts)
	}
	e, a, o := got.Accounts[0], got.Accounts[1], got.Accounts[2]
	if e.Language != i18n.EN || e.BlockedMS == nil || e.DeletedMS == nil || e.You || e.Products != 0 || e.Sessions != 0 || e.LastSignInMS != nil || e.PendingEmail != nil {
		t.Errorf("blocked and deleted account %+v", e)
	}
	if a.ID != admin || !a.You || a.Role != RoleAdmin {
		t.Errorf("the admin %+v, want you", a)
	}
	if o.Role != RoleUser || o.Language != i18n.NL || o.Products != 1 || o.ActiveProducts != 1 || o.Sessions != 1 || o.BlockedMS != nil || o.DeletedMS != nil ||
		o.PendingEmail == nil || *o.PendingEmail != "nieuw@voorbeeld.nl" || o.CreatedMS > now.Add(-23*time.Hour).UnixMilli() {
		t.Errorf("old account %+v, want 1 product (on), 1 working session and the waiting address", o)
	}
	if len(got.PendingSignups) != 1 || got.PendingSignups[0].Email != "wacht@voorbeeld.nl" ||
		got.PendingSignups[0].ExpiresMS-got.PendingSignups[0].StartedMS != time.Hour.Milliseconds() {
		t.Errorf("pending sign-ups %+v, want only the one that can still be confirmed", got.PendingSignups)
	}
	if _, err := s.AdminAccount(t.Context(), admin, "0192f3a4-0000-7000-8000-000000000000", now); !errors.Is(err, ErrAdminNotFound) {
		t.Errorf("an unknown account: %v", err)
	}
}

func TestLastSignInIsNoted(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin := testkit.Admin(t, s.DB)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if adminOf(t, s, admin, user).LastSignInMS != nil {
		t.Fatal("an account that never signed in has a sign-in")
	}
	in, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123")
	if !ok {
		t.Fatal("sign-in")
	}
	made, err := s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{1}, 32), UserID: user, PasswordHash: in.Hash, CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
	if err != nil || made != 1 {
		t.Fatalf("session: %d %v", made, err)
	}
	if got := adminOf(t, s, admin, user).LastSignInMS; got == nil || *got != now.UnixMilli() {
		t.Fatalf("last sign-in %v, want %d", got, now.UnixMilli())
	}

	// The code of a sign-up signs its new account in.
	password, _ := HashNewPassword("long enough pw")
	ticket, err := s.StartSignup(t.Context(), SignupStart{Email: "nieuw@voorbeeld.nl", Password: password, Lang: i18n.NL}, testSite, now)
	if err != nil {
		t.Fatal(err)
	}
	var subject string
	if err := s.DB.QueryRow(t.Context(), `SELECT subject FROM emails WHERE address = 'nieuw@voorbeeld.nl' AND kind = 'signup_code'`).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	code := regexp.MustCompile(`\d{6}`).FindString(subject)
	later := now.Add(time.Minute)
	done, err := s.VerifySignupCode(t.Context(), ticket, code, testNetwork, nextSession(7, later), later)
	if err != nil {
		t.Fatal(err)
	}
	if got := adminOf(t, s, admin, done.User).LastSignInMS; got == nil || *got != later.UnixMilli() {
		t.Fatalf("last sign-in after the sign-up %v, want %d", got, later.UnixMilli())
	}
}

// Every action refuses the admin's own account, another admin (sign-out
// apart), a deleted account and one that doesn't exist.
func TestAdminActionRefusals(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	other := newAccount(t, s, "beheer@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, other)
	deleted := newAccount(t, s, "weg@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted)
	cases := []struct {
		target string
		action AdminAction
		want   error
	}{
		{admin, AdminSignOut, ErrAdminSelf},
		{admin, AdminReset, ErrAdminSelf},
		{admin, AdminBlock, ErrAdminSelf},
		{admin, AdminUnblock, ErrAdminSelf},
		{admin, AdminDelete, ErrAdminSelf},
		{other, AdminReset, ErrAdminTargetAdmin},
		{other, AdminBlock, ErrAdminTargetAdmin},
		{other, AdminDelete, ErrAdminTargetAdmin},
		{other, AdminSignOut, nil},
		{other, AdminUnblock, nil},
		{deleted, AdminSignOut, ErrAdminTargetDeleted},
		{deleted, AdminReset, ErrAdminTargetDeleted},
		{deleted, AdminBlock, ErrAdminTargetDeleted},
		{deleted, AdminDelete, ErrAdminTargetDeleted},
		{deleted, AdminUnblock, nil},
		{"0192f3a4-0000-7000-8000-000000000000", AdminSignOut, ErrAdminNotFound},
		{"0192f3a4-0000-7000-8000-000000000000", AdminDelete, ErrAdminNotFound},
	}
	for _, tc := range cases {
		if err := s.CheckAdminAction(t.Context(), admin, tc.target, tc.action); !errors.Is(err, tc.want) {
			t.Errorf("check %s on %s: %v, want %v", tc.action, tc.target, err, tc.want)
		}
		if err := s.AdminAction(t.Context(), admin, own, tc.target, tc.action, testSite, now); !errors.Is(err, tc.want) {
			t.Errorf("%s on %s: %v, want %v", tc.action, tc.target, err, tc.want)
		}
	}
	if kinds, _ := queuedEmails(t, s, other); len(kinds) != 0 {
		t.Errorf("an admin got emails %v", kinds)
	}
}

func TestAdminSignsAnAccountOut(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin := testkit.Admin(t, s.DB)
	own := addSession(t, s, admin, 9)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	addSession(t, s, user, 1)
	addSession(t, s, user, 2)
	if err := s.AdminAction(t.Context(), admin, own, user, AdminSignOut, testSite, now); err != nil {
		t.Fatal(err)
	}
	if sessionsOf(t, s, user) != 0 || adminOf(t, s, admin, user).Sessions != 0 {
		t.Error("sessions left")
	}
	if _, err := s.Queries.GetSession(t.Context(), own); err != nil {
		t.Errorf("the admin's own session: %v", err)
	}
	if kinds, _ := queuedEmails(t, s, user); len(kinds) != 0 {
		t.Errorf("emails %v, want none", kinds)
	}
}

// The admin is checked again under the action's locks: an admin made a normal
// user by remove-admin, or whose session ended, since the request came in
// changes nothing.
func TestAdminActionChecksTheAdminAgain(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	addSession(t, s, user, 1)
	execSQL(t, s, `UPDATE users SET role = 'user' WHERE id = $1`, admin)
	for _, action := range AdminActions {
		if err := s.AdminAction(t.Context(), admin, own, user, action, testSite, now); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("%s by an admin removed since: %v, want ErrNotAdmin", action, err)
		}
	}
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, admin)
	execSQL(t, s, `DELETE FROM sessions WHERE token_hash = $1`, own)
	for _, action := range AdminActions {
		if err := s.AdminAction(t.Context(), admin, own, user, action, testSite, now); !errors.Is(err, ErrSessionEnded) {
			t.Errorf("%s by an admin whose session ended: %v, want ErrSessionEnded", action, err)
		}
	}
	if got := adminOf(t, s, admin, user); got.Sessions != 1 || got.BlockedMS != nil || got.DeletedMS != nil {
		t.Errorf("the account changed: %+v", got)
	}
	if kinds, _ := queuedEmails(t, s, user); len(kinds) != 0 {
		t.Errorf("emails %v, want none", kinds)
	}
}

func TestAdminSendsAResetLink(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	user := newAccount(t, s, "me@example.com", "old password 123", i18n.EN)
	// The form's emails count: three in an hour, from both together.
	if _, outcome, err := s.RequestReset(t.Context(), "me@example.com", testSite, now); err != nil || outcome != ResetSent {
		t.Fatalf("the form: %q %v", outcome, err)
	}
	for i := range 2 {
		if err := s.AdminAction(t.Context(), admin, own, user, AdminReset, testSite, now.Add(time.Duration(i+1)*time.Minute)); err != nil {
			t.Fatalf("reset %d: %v", i+1, err)
		}
	}
	if err := s.AdminAction(t.Context(), admin, own, user, AdminReset, testSite, now.Add(3*time.Minute)); !errors.Is(err, ErrAdminResetRecent) {
		t.Fatalf("the fourth in an hour: %v", err)
	}
	var subject, text string
	if err := s.DB.QueryRow(t.Context(), `SELECT subject, text_body FROM emails WHERE user_id = $1 AND kind = 'password_reset' AND failed_at IS NULL`, user).Scan(&subject, &text); err != nil {
		t.Fatalf("want one reset email waiting, the newest: %v", err)
	}
	if subject != i18n.T(i18n.EN, "mail.reset.subject") {
		t.Errorf("subject %q, want the form's, in English", subject)
	}
	if got, err := s.CheckReset(t.Context(), tokenIn(t, text), now.Add(3*time.Minute)); err != nil || got != "me@example.com" {
		t.Fatalf("the link: %q %v", got, err)
	}
	// An hour after the first, another may go.
	if err := s.AdminAction(t.Context(), admin, own, user, AdminReset, testSite, now.Add(61*time.Minute)); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	// A blocked account gets none.
	if err := s.AdminAction(t.Context(), admin, own, user, AdminBlock, testSite, now.Add(62*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.AdminAction(t.Context(), admin, own, user, AdminReset, testSite, now.Add(63*time.Minute)); !errors.Is(err, ErrAdminTargetBlocked) {
		t.Fatalf("reset of a blocked account: %v", err)
	}
}

func TestBlockAndUnblock(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	user := newAdminTarget(t, s, "ik@voorbeeld.nl", i18n.NL)
	session := addSession(t, s, user.id, 1)
	if _, err := s.RequestEmailChange(t.Context(), user.id, session, "nieuw@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	reset := tokenIn(t, lastText(t, s, "ik@voorbeeld.nl"))
	code, _, err := s.NewTelegramCode(t.Context(), user.id, now)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO search_jobs (user_id, query) VALUES ($1, 'ps5')`, user.id)
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Sam', now())`, user.id)
	execSQL(t, s, `UPDATE watches SET alerts_enabled = true WHERE id = $1`, user.on)
	addAlert := func(item string) {
		t.Helper()
		execSQL(t, s, `INSERT INTO watch_listings (watch_id, item_id, first_seen_at, last_seen_at, price_cents, price_type, alert_anchor_cents)
			VALUES ($1, $2, now(), now(), 25000, 'FIXED', 25000)`, user.on, item)
		execSQL(t, s, `INSERT INTO alerts (watch_id, item_id, kind, event_key, search_key, price_cents, price_type, created_at)
			VALUES ($1, $2, 'new', 'new:' || $2, repeat('a', 64), 25000, 'FIXED', now())`, user.on, item)
	}
	addAlert("m1")
	// A scraper is checking the product as the block comes.
	claim, err := s.ClaimWatch(t.Context(), now, ClaimOptions{})
	if err != nil || claim.ID != user.on {
		t.Fatalf("claim before the block: %+v %v", claim, err)
	}

	if err := s.AdminAction(t.Context(), admin, own, user.id, AdminBlock, testSite, now); err != nil {
		t.Fatal(err)
	}
	blocked := adminOf(t, s, admin, user.id)
	if blocked.BlockedMS == nil || blocked.Sessions != 0 || blocked.PendingEmail != nil || blocked.ActiveProducts != 1 {
		t.Fatalf("after the block %+v: want blocked, no sessions, nothing waiting, the product still on", blocked)
	}
	// The check that ran throws its results away.
	if _, err := s.ForWatch(user.on).RecordClaimed(t.Context(), nil, manualTestConfig(), claim, now); !errors.Is(err, ErrSettingsChanged) {
		t.Errorf("a check that ran during the block saved: %v", err)
	}
	if err := s.FinishWatch(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	// Signing in: the password is still right, but nothing gets a session.
	in, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123")
	if !ok || in.BlockedAt == nil {
		t.Fatalf("sign-in %+v %v, want it to know the account is blocked", in, ok)
	}
	if made, err := s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{6}, 32), UserID: user.id, PasswordHash: in.Hash, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil || made != 0 {
		t.Errorf("a session for a blocked account: %d %v", made, err)
	}
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, session, user.id)
	if _, err := s.Queries.GetSession(t.Context(), session); err == nil {
		t.Error("a blocked account's session works")
	}
	if err := s.EndSessions(t.Context(), user.id, session, nextSession(8, now), now); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("an action of a blocked account's session: %v", err)
	}
	execSQL(t, s, `DELETE FROM sessions WHERE token_hash = $1`, session)
	// The links: the reset link sent before, a new one from the form, and a
	// link that got past the block.
	if _, err := s.CheckReset(t.Context(), reset, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Errorf("the reset link from before the block: %v", err)
	}
	if _, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now.Add(time.Minute)); err != nil || outcome != ResetBlocked {
		t.Errorf("the form for a blocked account: %q %v", outcome, err)
	}
	execSQL(t, s, `INSERT INTO password_resets (token_hash, user_id, created_at, expires_at, by_server) VALUES ($1, $2, now(), now() + interval '1 hour', false)`, tokenHash("past the block"), user.id)
	password, _ := HashNewPassword("new password 456")
	if _, _, err := s.ConfirmReset(t.Context(), "past the block", password, testSite, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Errorf("a form link of a blocked account: %v", err)
	}
	if linked, err := s.LinkTelegramChat(t.Context(), 0, code, 556, "Sam", now); err != nil || linked.Linked {
		t.Errorf("a blocked account's Telegram code linked a chat: %+v %v", linked, err)
	}
	// A request that was under way as the block came can still make a code;
	// it doesn't work either.
	late, _, err := s.NewTelegramCode(t.Context(), user.id, now)
	if err != nil {
		t.Fatal(err)
	}
	if linked, err := s.LinkTelegramChat(t.Context(), 0, late, 556, "Sam", now); err != nil || linked.Linked {
		t.Errorf("a code made after the block linked a chat: %+v %v", linked, err)
	}
	if _, err := MakeAdmin(t.Context(), s.DB, "ik@voorbeeld.nl"); err == nil {
		t.Error("make-admin made a blocked account an admin")
	}
	var job string
	if err := s.DB.QueryRow(t.Context(), `SELECT status FROM search_jobs WHERE user_id = $1`, user.id).Scan(&job); err != nil || job != "failed" {
		t.Errorf("price check %q (%v)", job, err)
	}
	// So can a price check: the scrapers neither run it nor wait for it.
	execSQL(t, s, `INSERT INTO search_jobs (user_id, query, created_at) VALUES ($1, 'ps4', $2)`, user.id, now)
	if job, err := s.Queries.ClaimSearchJob(t.Context(), db.ClaimSearchJobParams{ScraperID: &s.ScraperID, Now: &now, Since: now.Add(-PriceCheckClaimWindow)}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a scraper claimed a price check made after the block: %+v %v", job, err)
	}
	if waiting, err := s.Queries.PendingSearchJobs(t.Context(), now.Add(-PriceCheckClaimWindow)); err != nil || waiting {
		t.Errorf("the scrapers wait for a blocked account's price check: %v %v", waiting, err)
	}
	kinds, texts := emailsTo(t, s, "ik@voorbeeld.nl")
	if len(kinds) != 1 || kinds[0] != string(mail.KindPasswordReset) || texts[0] != "" {
		t.Errorf("emails %v %q: want only the reset email from before, cancelled", kinds, texts)
	}
	// Its products: not checked and no alerts, also from a check that ran
	// as the block came, until it is unblocked.
	var cancelled string
	if err := s.DB.QueryRow(t.Context(), `SELECT state FROM alerts WHERE event_key = 'new:m1'`).Scan(&cancelled); err != nil || cancelled != "cancelled" {
		t.Errorf("the alert waiting at the block: %q %v", cancelled, err)
	}
	later := now.Add(10 * time.Minute)
	if err := s.AdminAction(t.Context(), admin, own, user.id, AdminBlock, testSite, later); err != nil {
		t.Fatal(err)
	}
	if again := adminOf(t, s, admin, user.id); again.BlockedMS == nil || *again.BlockedMS != *blocked.BlockedMS {
		t.Errorf("a second block moved the time: %v, want %v", again.BlockedMS, *blocked.BlockedMS)
	}
	addAlert("m2")
	s.Clock = func() time.Time { return later }
	if due, err := s.WatchDue(t.Context()); err != nil || due {
		t.Errorf("a blocked account's product is due: %v %v", due, err)
	}
	for _, only := range []string{"", user.on} {
		if _, err := s.ClaimWatch(t.Context(), later, ClaimOptions{Only: only}); !errors.Is(err, ErrNotDue) {
			t.Errorf("claim %q of a blocked account's product: %v", only, err)
		}
	}
	if rows, err := s.Queries.WatchesWithPendingAlerts(t.Context(), later); err != nil || len(rows) != 0 {
		t.Errorf("alerts to send for a blocked account: %v %v", rows, err)
	}

	if err := s.AdminAction(t.Context(), admin, own, user.id, AdminUnblock, testSite, later); err != nil {
		t.Fatal(err)
	}
	var on, off bool
	if err := s.DB.QueryRow(t.Context(), `SELECT (SELECT enabled FROM watches WHERE id = $1), (SELECT enabled FROM watches WHERE id = $2)`, user.on, user.off).Scan(&on, &off); err != nil || !on || off {
		t.Fatalf("after the unblock: on %v, off %v (%v); want them as they were", on, off, err)
	}
	// The block unlinked Telegram (#107): the owner links it again, and
	// only then do alerts go out.
	if rows, err := s.Queries.WatchesWithPendingAlerts(t.Context(), later); err != nil || len(rows) != 0 {
		t.Errorf("alerts to send after the unblock, without Telegram: %v %v", rows, err)
	}
	if _, err := s.Queries.TelegramChatOfUser(t.Context(), user.id); err == nil {
		t.Error("the block kept the Telegram link")
	}
	if claim, err := s.ClaimWatch(t.Context(), later, ClaimOptions{}); err != nil || claim.ID != user.on {
		t.Errorf("claim after the unblock: %+v %v", claim, err)
	}
	if adminOf(t, s, admin, user.id).BlockedMS != nil {
		t.Error("still blocked")
	}
	if _, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123"); !ok {
		t.Error("the password stopped working")
	}
	if kinds, _ := emailsTo(t, s, "ik@voorbeeld.nl"); len(kinds) != 1 {
		t.Errorf("emails %v: a block and an unblock send nothing", kinds)
	}
}

// An undo link still puts a blocked account's address back, but leads to no
// new password: the account can't sign in.
func TestUndoOfABlockedAccountGivesNoReset(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	undo := confirmChange(t, s, user, addSession(t, s, user, 1), "ik@voorbeeld.nl", "nieuw@voorbeeld.nl", now)
	if err := s.AdminAction(t.Context(), admin, own, user, AdminBlock, testSite, now); err != nil {
		t.Fatal(err)
	}
	email, reset, err := s.UndoEmailChange(t.Context(), undo, now.Add(time.Hour))
	if err != nil || email != "ik@voorbeeld.nl" || reset != "" {
		t.Fatalf("undo: %q %q %v, want the address back and no reset link", email, reset, err)
	}
}

func TestAdminDeletesAnAccount(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	admin, own := signedInAdmin(t, s)
	user := newAdminTarget(t, s, "ik@voorbeeld.nl", i18n.EN)
	addSession(t, s, user.id, 1)
	execSQL(t, s, `INSERT INTO search_jobs (user_id, query) VALUES ($1, 'ps5')`, user.id)
	if err := s.AdminAction(t.Context(), admin, own, user.id, AdminDelete, testSite, now); err != nil {
		t.Fatal(err)
	}
	got := adminOf(t, s, admin, user.id)
	if got.DeletedMS == nil || got.Products != 0 || got.Sessions != 0 {
		t.Fatalf("after the delete %+v", got)
	}
	var deletedAt time.Time
	var archived int
	if err := s.DB.QueryRow(t.Context(), `SELECT u.deleted_at, count(*) FROM users u JOIN watches w ON w.user_id = u.id AND w.archived_at = u.deleted_at AND NOT w.enabled WHERE u.id = $1 GROUP BY u.deleted_at`, user.id).Scan(&deletedAt, &archived); err != nil || archived != 2 {
		t.Fatalf("archived with the delete: %d (%v), want both products", archived, err)
	}
	var job string
	if err := s.DB.QueryRow(t.Context(), `SELECT status FROM search_jobs WHERE user_id = $1`, user.id).Scan(&job); err != nil || job != "failed" {
		t.Errorf("price check %q (%v)", job, err)
	}
	var subject, text string
	if err := s.DB.QueryRow(t.Context(), `SELECT subject, text_body FROM emails WHERE user_id = $1 AND kind = $2`, user.id, mail.KindAccountDeleted).Scan(&subject, &text); err != nil || subject != i18n.T(i18n.EN, "mail.deleted.subject") {
		t.Errorf("the deleted email: %q %v, want it in English", subject, err)
	}
	// It says an admin did it, and offers the restore: the account isn't blocked.
	if !strings.Contains(text, "An admin of Marktplaats Monitor deleted your account") || !strings.Contains(text, "Restore account") || strings.Contains(text, "You deleted") {
		t.Errorf("the deleted email's text:\n%s", text)
	}
	// Signing in can restore it, as after deleting it yourself.
	if in, ok := s.CheckSignIn("ik@voorbeeld.nl", "old password 123"); !ok || in.DeletedAt == nil || in.BlockedAt != nil {
		t.Errorf("sign-in %+v %v", in, ok)
	}
	if err := s.WithWatchesLocked(t.Context(), func(q *db.Queries) error {
		_, err := LockDeletedAccount(t.Context(), q, user.id, time.Now())
		return err
	}); err != nil {
		t.Errorf("a restore can't find the account: %v", err)
	}
}
