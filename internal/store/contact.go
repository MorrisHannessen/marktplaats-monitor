package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// ContactsPerDay caps the contact form's messages from signed-out visitors
// in a day, all IPs together. Every one is an email from the provider's
// quota, which the sign-up codes and reset links need too; an IPv6 network
// has many /64s to send from. A signed-in account has ContactsPerAccountDay
// of its own instead, apart from them (#109).
// ContactsPerAccountsDay caps all signed-in accounts together, which an
// address with many inboxes could otherwise multiply.
const (
	ContactsPerDay         = 30
	ContactsPerAccountDay  = 5
	ContactsPerAccountsDay = 100
)

// ErrContactBusy: the day's messages are used up.
var ErrContactBusy = i18n.E("contact.busy")

// contactLimits are the day's counts for account, or for everyone signed
// out when account is "".
func contactLimits(account string) []codeLimit {
	if account == "" {
		return []codeLimit{{"contact:*", ContactsPerDay, 24 * time.Hour}}
	}
	return []codeLimit{
		{"contact:" + account, ContactsPerAccountDay, 24 * time.Hour},
		{"contact:accounts", ContactsPerAccountsDay, 24 * time.Hour},
	}
}

// ContactBusy is whether account's messages of the day are used up, or
// everyone's signed out when account is "". It counts nothing; QueueContactFor
// counts and checks again.
func (s *Store) ContactBusy(ctx context.Context, account string, now time.Time) (bool, error) {
	return over(ctx, s.Queries, contactLimits(account), now)
}

// QueueContactFor is QueueContact counted against account's messages of the
// day (or everyone's signed out, for ""), in one transaction: a message
// over them is ErrContactBusy and isn't queued.
func (s *Store) QueueContactFor(ctx context.Context, to, from, account string, lang i18n.Lang, message string, now time.Time) error {
	if s.MailOff {
		return mailOff(mail.KindContact)
	}
	m := mail.Contact(from, lang, message)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		for _, l := range contactLimits(account) {
			n, err := q.CountCodeLimit(ctx, db.CountCodeLimitParams{Key: l.key, Now: now, WindowStart: now.Add(-l.window)})
			if err != nil {
				return err
			}
			if n > l.max {
				return ErrContactBusy
			}
		}
		_, err := q.QueueContactEmail(ctx, db.QueueContactEmailParams{
			Address: to, ReplyTo: &from,
			Subject: m.Subject, TextBody: m.Text, HtmlBody: m.HTML,
			CreatedAt: now, ExpiresAt: now.Add(ContactEmailLifetime),
		})
		return err
	})
}

// contactsToday is the signed-out messages of the day, for the metrics.
func (s *Store) contactsToday(ctx context.Context, now time.Time) (int32, error) {
	l := contactLimits("")[0]
	return s.Queries.CodeLimit(ctx, db.CodeLimitParams{Key: l.key, WindowStart: now.Add(-l.window)})
}

// ContactEmailLifetime is how long a message from the contact form waits in
// the outbox for the provider: it isn't urgent, and has no link that expires.
const ContactEmailLifetime = 3 * 24 * time.Hour

// QueueContact puts a visitor's message from the question form on the
// homepage in the outbox, to the site's own address to, with the visitor's
// address from as its Reply-To. It has no account: nobody owns the row, and
// once sent or given up its content and from go, like every email's. lang is
// the language of the page the visitor wrote from. While email is off it is
// ErrMailOff and queues nothing, and without room in the budget ErrMailBudget.
func (s *Store) QueueContact(ctx context.Context, to, from string, lang i18n.Lang, message string, now time.Time) error {
	if s.MailOff {
		return mailOff(mail.KindContact)
	}
	m := mail.Contact(from, lang, message)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := s.takeMailBudget(ctx, q, mail.KindContact, now); err != nil {
			return err
		}
		_, err := q.QueueContactEmail(ctx, db.QueueContactEmailParams{
			Address: to, ReplyTo: &from,
			Subject: m.Subject, TextBody: m.Text, HtmlBody: m.HTML,
			CreatedAt: now, ExpiresAt: now.Add(ContactEmailLifetime),
		})
		return err
	})
}
