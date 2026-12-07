package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// The outbox (#16): a request only adds a row to emails, and the web app's
// outbox loop (internal/outbox) sends it. So a request never waits for the
// email provider, and an email is retried while the provider is down.

// ErrMailOff refuses what needs an email while email is switched off
// (MAIL_ENABLED=false).
var ErrMailOff = i18n.E("mail.off")

// forItsEmail are the emails an action is for: its link or code is the only
// way on, so without email the action makes no sense. The sign-up's "Je hebt
// al een account" stands in for a code, and is refused like one, so a taken
// address isn't told apart from a free one.
var forItsEmail = map[mail.Kind]bool{
	mail.KindPasswordReset: true,
	mail.KindEmailChange:   true,
	mail.KindSignupCode:    true,
	mail.KindReauthCode:    true,
	mail.KindAccountExists: true,
	mail.KindContact:       true,
}

// mailOff is what queueing an email of kind does while email is switched off:
// nothing is queued. An action that is for its email gets ErrMailOff, so its
// transaction rolls back and leaves no link that nobody got; one whose email
// only tells what happened goes ahead without it. The routes refuse the first
// kind before they start, and say why (internal/web).
func mailOff(kind mail.Kind) error {
	if forItsEmail[kind] {
		return ErrMailOff
	}
	return nil
}

// queueEmail adds an email for account user to the outbox. It is due at once,
// and given up if it isn't sent by expires. While email is off it queues
// nothing (mailOff); without room in the budget it is ErrMailBudget (#106).
func (s *Store) queueEmail(ctx context.Context, q *db.Queries, user, address string, kind mail.Kind, m mail.Message, now, expires time.Time) error {
	return s.queueEmailAs(ctx, q, MailGroupOf(kind), user, address, kind, m, now, expires)
}

// queueEmailAs is queueEmail with the budget's group given: the reset form's
// link is public (#106), an admin's reset is the account's. A notice the
// budget or NoticesPerDay has no room for is skipped: the action it tells of
// goes ahead.
func (s *Store) queueEmailAs(ctx context.Context, q *db.Queries, group MailGroup, user, address string, kind mail.Kind, m mail.Message, now, expires time.Time) error {
	if s.MailOff {
		return mailOff(kind)
	}
	if group == MailNotices {
		n, err := q.CountUserEmailsOfKind(ctx, db.CountUserEmailsOfKindParams{UserID: &user, Kind: string(kind), Since: now.Add(-24 * time.Hour)})
		if err != nil || n >= NoticesPerDay {
			return err
		}
	}
	if err := s.takeMailGroup(ctx, q, group, now); err != nil {
		if group == MailNotices && errors.Is(err, ErrMailBudget) {
			return nil
		}
		return err
	}
	_, err := q.QueueEmail(ctx, db.QueueEmailParams{
		UserID: &user, Address: address, Kind: string(kind),
		Subject: m.Subject, TextBody: m.Text, HtmlBody: m.HTML,
		CreatedAt: now, ExpiresAt: expires,
	})
	return err
}

// queueSignupEmail adds an email for a pending sign-up (#18), which has no
// account yet: it goes with the sign-up. Like queueEmail, it queues nothing
// while email is off.
func (s *Store) queueSignupEmail(ctx context.Context, q *db.Queries, signup, address string, kind mail.Kind, m mail.Message, now, expires time.Time) error {
	if s.MailOff {
		return mailOff(kind)
	}
	if err := s.takeMailBudget(ctx, q, kind, now); err != nil {
		return err
	}
	_, err := q.QueueSignupEmail(ctx, db.QueueSignupEmailParams{
		SignupID: &signup, Address: address, Kind: string(kind),
		Subject: m.Subject, TextBody: m.Text, HtmlBody: m.HTML,
		CreatedAt: now, ExpiresAt: expires,
	})
	return err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// OutboxEmail is an email the outbox loop is about to send.
type OutboxEmail struct {
	// User is "" for the code of a sign-up that has no account yet (#18), and
	// for a message from the contact form.
	ID, User, Address string
	// ReplyTo is the visitor's address on a message from the contact form,
	// and "" on every other email: those use MAIL_REPLY_TO.
	ReplyTo string
	Kind    mail.Kind
	Message mail.Message
	// Attempts counts this one.
	Attempts int
}

// ClaimDueEmail returns the email that has waited longest of those due, or
// false when none is. It is held until heldUntil, so a copy that stops while
// sending it doesn't keep it: it goes out after that.
func (s *Store) ClaimDueEmail(ctx context.Context, now, heldUntil time.Time) (OutboxEmail, bool, error) {
	row, err := s.Queries.ClaimDueEmail(ctx, db.ClaimDueEmailParams{Now: now, HeldUntil: heldUntil})
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxEmail{}, false, nil
	}
	if err != nil {
		return OutboxEmail{}, false, err
	}
	return OutboxEmail{
		ID: row.ID, User: deref(row.UserID), Address: row.Address, ReplyTo: deref(row.ReplyTo), Kind: mail.Kind(row.Kind),
		Message:  mail.Message{Subject: row.Subject, Text: row.TextBody, HTML: row.HtmlBody},
		Attempts: int(row.Attempts),
	}, true, nil
}

// EmailSent marks an email sent and empties it, so a reset link doesn't stay
// in the database, nor a visitor's address and message.
func (s *Store) EmailSent(ctx context.Context, id string, now time.Time) error {
	return s.Queries.EmailSent(ctx, db.EmailSentParams{ID: id, Now: &now})
}

// EmailFailed keeps an email for another try at next. reason must hold no
// address or link: it stays in the database.
func (s *Store) EmailFailed(ctx context.Context, id string, next time.Time, reason string) error {
	return s.Queries.EmailFailed(ctx, db.EmailFailedParams{ID: id, NextAttemptAt: next, Error: reason})
}

// GiveUpEmail gives an email up at once and empties it: the provider will never
// take it. reason must hold no address or link.
func (s *Store) GiveUpEmail(ctx context.Context, id string, now time.Time, reason string) error {
	return s.Queries.GiveUpEmail(ctx, db.GiveUpEmailParams{ID: id, Now: &now, Error: reason})
}

// ExpireEmails gives up the emails that weren't sent before they expired, and
// empties them. It returns how many.
func (s *Store) ExpireEmails(ctx context.Context, now time.Time) (int64, error) {
	return s.Queries.ExpireEmails(ctx, &now)
}

// DeleteOldEmails deletes the rows of emails made before before, sent or not.
func (s *Store) DeleteOldEmails(ctx context.Context, before time.Time) error {
	return s.Queries.DeleteOldEmails(ctx, before)
}

// WithMailerLock runs fn while this web copy holds the outbox, and reports
// whether it ran: one copy sends at a time, so an email goes out once.
func (s *Store) WithMailerLock(ctx context.Context, fn func() error) (bool, error) {
	return s.withConnectionLock(ctx, (*db.Queries).TryLockMailer, (*db.Queries).UnlockMailer, fn)
}
