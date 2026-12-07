package store

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/testkit"
)

const testSite = "https://monitor.example"

// queuedEmails returns the kind and text of every email in the outbox for an
// account, oldest first.
func queuedEmails(t *testing.T, s *Store, user string) (kinds []string, texts []string) {
	t.Helper()
	rows, err := s.DB.Query(t.Context(), `SELECT kind, text_body FROM emails WHERE user_id = $1 ORDER BY created_at, id`, user)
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

var linkToken = regexp.MustCompile(`#t=([0-9a-f]{64})`)

// tokenIn returns the token of the reset link in an email's text.
func tokenIn(t *testing.T, text string) string {
	t.Helper()
	match := linkToken.FindStringSubmatch(text)
	if match == nil {
		t.Fatalf("no reset link in %q", text)
	}
	return match[1]
}

func newAccount(t *testing.T, s *Store, email, password string, lang i18n.Lang) string {
	t.Helper()
	id, err := s.CreateAccount(email, password, lang)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestResetRequestSendsOnlyToNormalAccounts(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.EN)
	admin := testkit.Admin(t, s.DB)

	if _, outcome, err := s.RequestReset(t.Context(), "nobody@example.com", testSite, now); err != nil || outcome != ResetUnknown {
		t.Fatalf("unknown email: %q %v", outcome, err)
	}
	if id, outcome, err := s.RequestReset(t.Context(), testkit.AdminEmail, testSite, now); err != nil || outcome != ResetAdmin || id != admin {
		t.Fatalf("admin: %q %q %v", id, outcome, err)
	}
	if kinds, _ := queuedEmails(t, s, admin); len(kinds) != 0 {
		t.Fatalf("the form emailed an admin: %v", kinds)
	}
	// The email is found whatever its case and spaces, like sign-in finds it.
	id, outcome, err := s.RequestReset(t.Context(), "  IK@voorbeeld.nl ", testSite, now)
	if err != nil || outcome != ResetSent || id != user {
		t.Fatalf("normal account: %q %q %v", id, outcome, err)
	}
	kinds, texts := queuedEmails(t, s, user)
	if len(kinds) != 1 || kinds[0] != string(mail.KindPasswordReset) {
		t.Fatalf("emails %v, want one reset email", kinds)
	}
	// In the account's language, with a link from APP_URL.
	if !strings.Contains(texts[0], testSite+"/en/new-password#t=") || !strings.Contains(texts[0], "You asked for a new password") {
		t.Fatalf("email text %q", texts[0])
	}
	token := tokenIn(t, texts[0])
	var stored []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT token_hash FROM password_resets WHERE user_id = $1`, user).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, tokenHash(token)) || bytes.Contains(stored, []byte(token)) {
		t.Fatal("the token must be stored as its hash only")
	}
	if email, err := s.CheckReset(t.Context(), token, now); err != nil || email != "ik@voorbeeld.nl" {
		t.Fatalf("check: %q %v", email, err)
	}
}

func TestResetEmailsPerAccountAreLimited(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	for i := range ResetEmailsPerHour {
		if _, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now.Add(time.Duration(i)*time.Minute)); err != nil || outcome != ResetSent {
			t.Fatalf("request %d: %q %v", i+1, outcome, err)
		}
	}
	_, outcome, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now.Add(10*time.Minute))
	if err != nil || outcome != ResetLimited {
		t.Fatalf("request %d: %q %v, want the limit", ResetEmailsPerHour+1, outcome, err)
	}
	if kinds, _ := queuedEmails(t, s, user); len(kinds) != ResetEmailsPerHour {
		t.Fatalf("%d emails, want %d", len(kinds), ResetEmailsPerHour)
	}
	// An hour after the first, the account may get one again.
	if _, outcome, _ = s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now.Add(61*time.Minute)); outcome != ResetSent {
		t.Fatalf("an hour later: %q", outcome)
	}
}

func TestOnlyTheNewestUnexpiredLinkWorks(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	var tokens []string
	for i := range 2 {
		if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
			t.Fatal(err)
		}
		_, texts := queuedEmails(t, s, user)
		tokens = append(tokens, tokenIn(t, texts[i]))
	}
	first, second := tokens[0], tokens[1]
	if _, err := s.CheckReset(t.Context(), first, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("the older link: %v, want it replaced", err)
	}
	if _, err := s.CheckReset(t.Context(), second, now.Add(59*time.Minute)); err != nil {
		t.Fatalf("the newest link within the hour: %v", err)
	}
	if _, err := s.CheckReset(t.Context(), second, now.Add(61*time.Minute)); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("after an hour: %v, want it expired", err)
	}
	if _, err := s.CheckReset(t.Context(), strings.Repeat("0", 64), now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("a made-up token: %v", err)
	}
	// The replaced link's email, still waiting, went with it: no dead link goes
	// out, and no token stays in the outbox.
	var pending, replaced int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE failed_at IS NULL), count(*) FILTER (WHERE last_error = 'replaced' AND text_body = '') FROM emails WHERE user_id = $1`, user).Scan(&pending, &replaced); err != nil {
		t.Fatal(err)
	}
	if pending != 1 || replaced != 1 {
		t.Fatalf("%d emails waiting and %d cancelled, want 1 and 1", pending, replaced)
	}
}

func TestConfirmResetChangesThePasswordAndSignsOutEverywhere(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day'), ($3, $2, now() + interval '1 day')`,
		bytes.Repeat([]byte{1}, 32), user, bytes.Repeat([]byte{2}, 32))
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	_, texts := queuedEmails(t, s, user)
	token := tokenIn(t, texts[0])
	password, err := HashNewPassword("new password 456")
	if err != nil {
		t.Fatal(err)
	}
	id, email, err := s.ConfirmReset(t.Context(), token, password, testSite, now.Add(time.Minute))
	if err != nil || id != user || email != "ik@voorbeeld.nl" {
		t.Fatalf("confirm: %q %q %v", id, email, err)
	}
	if _, ok := s.CheckAccount("ik@voorbeeld.nl", "old password 123"); ok {
		t.Error("the old password still works")
	}
	// A sign-in that checked the old password just before the reset gets no
	// session; one with the new password does.
	in, ok := s.CheckSignIn("ik@voorbeeld.nl", "new password 456")
	if !ok {
		t.Fatal("the new password doesn't sign in")
	}
	newHash := in.Hash
	for _, c := range []struct {
		hash []byte
		want int64
	}{{bytes.Repeat([]byte{9}, 32), 0}, {newHash, 1}} {
		made, err := s.Queries.CreateSessionIfPassword(t.Context(), db.CreateSessionIfPasswordParams{TokenHash: bytes.Repeat([]byte{byte(c.want) + 3}, 32), UserID: user, PasswordHash: c.hash, CreatedAt: now, ExpiresAt: now.Add(time.Hour)})
		if err != nil || made != c.want {
			t.Errorf("session for a sign-in that checked %x: %d (%v), want %d", c.hash[:4], made, err, c.want)
		}
	}
	execSQL(t, s, `DELETE FROM sessions WHERE user_id = $1`, user)
	if id, ok := s.CheckAccount("ik@voorbeeld.nl", "new password 456"); !ok || id != user {
		t.Error("the new password doesn't work")
	}
	var sessions int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE user_id = $1`, user).Scan(&sessions); err != nil || sessions != 0 {
		t.Errorf("%d sessions left, want every one ended (%v)", sessions, err)
	}
	kinds, texts := queuedEmails(t, s, user)
	if len(kinds) != 2 || kinds[1] != string(mail.KindPasswordChanged) {
		t.Fatalf("emails %v, want the reset and then the changed email", kinds)
	}
	if !strings.Contains(texts[1], testSite+"/wachtwoord-vergeten") || !strings.Contains(texts[1], "Je bent op al je apparaten uitgelogd") {
		t.Errorf("changed email %q", texts[1])
	}
	// Once.
	if _, _, err := s.ConfirmReset(t.Context(), token, password, testSite, now.Add(2*time.Minute)); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("a used link: %v", err)
	}
	if _, err := s.CheckReset(t.Context(), token, now.Add(2*time.Minute)); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("a used link, checked: %v", err)
	}
}

func TestAFormLinkDoesNotWorkForAnAdmin(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	_, texts := queuedEmails(t, s, user)
	token := tokenIn(t, texts[0])
	// The account becomes an admin after the email went out.
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, user)
	if _, err := s.CheckReset(t.Context(), token, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("check: %v, want refused for an admin", err)
	}
	password, _ := HashNewPassword("new password 456")
	if _, _, err := s.ConfirmReset(t.Context(), token, password, testSite, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatalf("confirm: %v, want refused for an admin", err)
	}
	if _, ok := s.CheckAccount("ik@voorbeeld.nl", "old password 123"); !ok {
		t.Fatal("the refused link changed the password")
	}
	// The server's link works for an admin, and the changed email says to use
	// the server again.
	serverToken, account, _, err := ServerReset(t.Context(), s.DB, "ik@voorbeeld.nl", false, now)
	if err != nil || account.ID != user || account.Role != RoleAdmin {
		t.Fatalf("server reset: %+v %v", account, err)
	}
	if _, err := s.CheckReset(t.Context(), token, now); !errors.Is(err, ErrResetLinkInvalid) {
		t.Fatal("the server's link must end the older one")
	}
	if _, _, err := s.ConfirmReset(t.Context(), serverToken, password, testSite, now); err != nil {
		t.Fatalf("confirm with the server's link: %v", err)
	}
	if _, ok := s.CheckAccount("ik@voorbeeld.nl", "new password 456"); !ok {
		t.Fatal("the server's link didn't change the password")
	}
	_, texts = queuedEmails(t, s, user)
	if last := texts[len(texts)-1]; !strings.Contains(last, "reset-password") || strings.Contains(last, "/wachtwoord-vergeten") {
		t.Errorf("an admin's changed email %q", last)
	}
	if _, _, _, err := ServerReset(t.Context(), s.DB, "nobody@example.com", false, now); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("an unknown email: %v", err)
	}
}

func TestMakeAdminEndsTheAccountsResetLinks(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	if _, err := MakeAdmin(t.Context(), s.DB, "ik@voorbeeld.nl"); err != nil {
		t.Fatal(err)
	}
	var links int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM password_resets`).Scan(&links); err != nil || links != 0 {
		t.Fatalf("%d links left after make-admin (%v)", links, err)
	}
}

// An address with a display name would reach someone else when the email is
// sent, so sign-up refuses it.
func TestSignUpRefusesAddressesWithANameInThem(t *testing.T) {
	s := testStore(t)
	for _, email := range []string{`"x"<victim@example.com>`, "victim@example.com,other@example.com", "a(b)@example.com", "a;b@example.com"} {
		if _, err := s.CreateAccount(email, "old password 123", i18n.NL); err == nil {
			t.Errorf("signed up %q", email)
		}
	}
	if _, err := s.CreateAccount("ik+monitor@voorbeeld.nl", "old password 123", i18n.NL); err != nil {
		t.Errorf("a plus address: %v", err)
	}
}

func TestPasswordRule(t *testing.T) {
	for _, password := range []string{"", "nine char", strings.Repeat("x", 201)} {
		if _, err := HashNewPassword(password); err == nil {
			t.Errorf("%d characters accepted", len(password))
		}
	}
	for _, password := range []string{"ten chars!", strings.Repeat("x", 200)} {
		if _, err := HashNewPassword(password); err != nil {
			t.Errorf("%d characters refused: %v", len(password), err)
		}
	}
	if err := SetPassword(t.Context(), db.New(nil), "id", PasswordHash{}); err == nil {
		t.Error("an unhashed password must not be stored")
	}
}

func TestOutboxSendsOnceAndEmptiesWhatItSent(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	email, ok, err := s.ClaimDueEmail(t.Context(), now, now.Add(2*time.Minute))
	if err != nil || !ok || email.User != user || email.Address != "ik@voorbeeld.nl" || email.Kind != mail.KindPasswordReset || email.Attempts != 1 {
		t.Fatalf("claim: %+v %v %v", email, ok, err)
	}
	if !strings.Contains(email.Message.HTML, "<!doctype html>") || email.Message.Subject != "Kies een nieuw wachtwoord" {
		t.Fatalf("message %+v", email.Message)
	}
	// Held: another claim before the hold ends finds nothing.
	if _, ok, _ := s.ClaimDueEmail(t.Context(), now.Add(time.Minute), now.Add(3*time.Minute)); ok {
		t.Fatal("a held email was claimed twice")
	}
	if err := s.EmailSent(t.Context(), email.ID, now); err != nil {
		t.Fatal(err)
	}
	var subject, text, html string
	if err := s.DB.QueryRow(t.Context(), `SELECT subject, text_body, html_body FROM emails WHERE id = $1`, email.ID).Scan(&subject, &text, &html); err != nil {
		t.Fatal(err)
	}
	if subject+text+html != "" {
		t.Fatal("a sent email keeps its content, reset link and all")
	}
	if _, ok, _ := s.ClaimDueEmail(t.Context(), now.Add(time.Hour), now.Add(time.Hour+2*time.Minute)); ok {
		t.Fatal("a sent email was claimed again")
	}
}

func TestOutboxRetriesUntilTheEmailExpires(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	email, _, _ := s.ClaimDueEmail(t.Context(), now, now.Add(2*time.Minute))
	if err := s.EmailFailed(t.Context(), email.ID, now.Add(30*time.Second), "connection refused"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.ClaimDueEmail(t.Context(), now.Add(10*time.Second), now.Add(time.Minute)); ok {
		t.Fatal("claimed before its next try")
	}
	again, ok, err := s.ClaimDueEmail(t.Context(), now.Add(31*time.Second), now.Add(3*time.Minute))
	if err != nil || !ok || again.ID != email.ID || again.Attempts != 2 {
		t.Fatalf("second try: %+v %v %v", again, ok, err)
	}
	// Past the link's hour it is given up and emptied, not sent late.
	if n, err := s.ExpireEmails(t.Context(), now.Add(ResetLinkLifetime+time.Second)); err != nil || n != 1 {
		t.Fatalf("expired %d (%v), want 1", n, err)
	}
	var text, reason string
	if err := s.DB.QueryRow(t.Context(), `SELECT text_body, last_error FROM emails WHERE id = $1`, email.ID).Scan(&text, &reason); err != nil || text != "" || reason != "connection refused" {
		t.Fatalf("an expired email: text %q, reason %q (%v)", text, reason, err)
	}
	if _, ok, _ := s.ClaimDueEmail(t.Context(), now.Add(2*time.Hour), now.Add(3*time.Hour)); ok {
		t.Fatal("an expired email was claimed")
	}
	if err := s.DeleteOldEmails(t.Context(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d emails left after deleting old ones (%v)", left, err)
	}
}
