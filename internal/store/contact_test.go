package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// contactRow is what the outbox keeps of an email: its owner, its Reply-To
// and its content.
func contactRow(t *testing.T, s *Store, id string) (owned bool, replyTo *string, subject, text, html string) {
	t.Helper()
	err := s.DB.QueryRow(t.Context(), `SELECT user_id IS NOT NULL OR signup_id IS NOT NULL, reply_to, subject, text_body, html_body FROM emails WHERE id = $1`, id).
		Scan(&owned, &replyTo, &subject, &text, &html)
	if err != nil {
		t.Fatal(err)
	}
	return owned, replyTo, subject, text, html
}

// A message from the contact form has no owner and carries the visitor's
// address as its Reply-To, until it is sent: then that goes with the content.
func TestContactEmailIsQueuedWithoutAnOwner(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	if err := s.QueueContact(t.Context(), "contact@monitor.example", "bezoeker@voorbeeld.nl", i18n.EN, "Werkt dit ook\nin België?", now); err != nil {
		t.Fatal(err)
	}
	email, ok, err := s.ClaimDueEmail(t.Context(), now, now.Add(time.Minute))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if email.Address != "contact@monitor.example" || email.ReplyTo != "bezoeker@voorbeeld.nl" || email.Kind != mail.KindContact || email.User != "" ||
		email.Message.Subject != "Bericht via de site van bezoeker@voorbeeld.nl" || !strings.Contains(email.Message.Text, "Werkt dit ook\nin België?") {
		t.Fatalf("claimed %+v", email)
	}
	if owned, replyTo, _, _, _ := contactRow(t, s, email.ID); owned || replyTo == nil || *replyTo != "bezoeker@voorbeeld.nl" {
		t.Fatalf("owned %v, reply_to %v", owned, replyTo)
	}
	// It waits a few days for the provider, not one.
	var expires time.Time
	if err := s.DB.QueryRow(t.Context(), `SELECT expires_at FROM emails WHERE id = $1`, email.ID).Scan(&expires); err != nil || expires.Sub(now.Add(ContactEmailLifetime)).Abs() > time.Millisecond {
		t.Fatalf("expires %v %v", expires, err)
	}
	if err := s.EmailSent(t.Context(), email.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, replyTo, subject, text, html := contactRow(t, s, email.ID); replyTo != nil || subject != "" || text != "" || html != "" {
		t.Fatalf("after sending: reply_to %v, %q %q %q", replyTo, subject, text, html)
	}
	// Other emails have no Reply-To of their own.
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, _, err := s.RequestReset(t.Context(), "ik@voorbeeld.nl", testSite, now); err != nil {
		t.Fatal(err)
	}
	if email, ok, err := s.ClaimDueEmail(t.Context(), now, now.Add(time.Minute)); err != nil || !ok || email.User != user || email.ReplyTo != "" {
		t.Fatalf("reset email %+v %v %v", email, ok, err)
	}
}

// Given up or expired, a contact email keeps no visitor's address either.
func TestContactEmailGivenUpOrExpiredIsEmptied(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for range 2 {
		if err := s.QueueContact(t.Context(), "contact@monitor.example", "bezoeker@voorbeeld.nl", i18n.NL, "Een goede vraag.", now); err != nil {
			t.Fatal(err)
		}
	}
	email, ok, err := s.ClaimDueEmail(t.Context(), now, now.Add(time.Minute))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := s.GiveUpEmail(t.Context(), email.ID, now, "bad address"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ExpireEmails(t.Context(), now.Add(ContactEmailLifetime)); err != nil || n != 1 {
		t.Fatalf("expired %d %v", n, err)
	}
	var left int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails WHERE reply_to IS NOT NULL OR subject <> '' OR text_body <> '' OR html_body <> ''`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d emails keep content %v", left, err)
	}
}

// While email is off the form's message is refused, and nothing is queued.
func TestContactEmailWithMailOff(t *testing.T) {
	s := testStore(t)
	s.MailOff = true
	if err := s.QueueContact(t.Context(), "contact@monitor.example", "bezoeker@voorbeeld.nl", i18n.NL, "Een goede vraag.", time.Now()); !errors.Is(err, ErrMailOff) {
		t.Fatalf("%v, want ErrMailOff", err)
	}
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM emails`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d emails %v", n, err)
	}
}

// Only a contact email may go without an owner.
func TestOnlyContactEmailsHaveNoOwner(t *testing.T) {
	s := testStore(t)
	_, err := s.DB.Exec(t.Context(), `INSERT INTO emails (address, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at)
		VALUES ('a@b.nl', 'password_reset', 's', 't', 'h', now(), now(), now())`)
	if err == nil || !strings.Contains(err.Error(), "emails_owner_check") {
		t.Fatalf("a reset email without an owner: %v", err)
	}
}
