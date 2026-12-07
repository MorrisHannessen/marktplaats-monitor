// Package outbox sends the emails that requests put in Postgres (#16). It runs
// in the web app, one copy at a time, like the Telegram sender.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// Mailer hands one email to a provider; *mail.Client is one.
type Mailer interface {
	Send(ctx context.Context, e mail.Envelope) error
}

const (
	// perRound bounds the emails one round sends, so the lock changes hands now
	// and then.
	perRound = 20
	// hold is how long a claimed email waits before another try, should the
	// copy sending it stop halfway. Longer than a send can take.
	hold = 2 * time.Minute
	// keep is how long the outbox keeps its rows, sent or not.
	keep = 30 * 24 * time.Hour
)

// backoff is the wait after the first, second and every later failure.
var backoff = [...]time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute}

func backoffAfter(attempts int) time.Duration {
	return backoff[min(max(attempts, 1), len(backoff))-1]
}

// Sender sends what the outbox holds.
type Sender struct {
	Store *store.Store
	// Mail is nil when SMTP isn't set up: the emails then wait, and expire.
	Mail Mailer
	// Fallback is the second provider, nil when there is none
	// (SMTP_FALLBACK_HOST): an email Mail refuses goes out through it at
	// once, such as when Mail's monthly limit is used up.
	Fallback Mailer
	Interval time.Duration
	Now      func() time.Time
	Logger   *slog.Logger
	// cleanedAt is when the OAuth clients nobody used were last cleaned up.
	cleanedAt time.Time
}

// oauthCleanEvery is how often the outbox loop deletes the OAuth clients
// that never got a Toestaan (#110).
const oauthCleanEvery = 10 * time.Minute

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sender) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

// Run sends emails until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for ctx.Err() == nil {
		if err := s.SendDue(ctx); err != nil && ctx.Err() == nil {
			s.logger().Error("send emails", "error", err)
		}
		if marktplaats.WaitContext(ctx, interval) != nil {
			return
		}
	}
}

// SendDue gives up the emails that expired, deletes old rows, and sends what
// is due, unless another web copy is doing so. A failure keeps the email for
// a later try and ends the round: when the provider is down, the rest would
// fail too.
func (s *Sender) SendDue(ctx context.Context) error {
	_, err := s.Store.WithMailerLock(ctx, func() error { return s.sendDue(ctx) })
	return err
}

func (s *Sender) sendDue(ctx context.Context) error {
	now := s.now()
	expired, err := s.Store.ExpireEmails(ctx, now)
	if err != nil {
		return err
	}
	if expired > 0 {
		s.logger().Warn("emails expired before they were sent", "count", expired)
	}
	if err = s.Store.DeleteOldEmails(ctx, now.Add(-keep)); err != nil {
		return err
	}
	// Reset, change and undo links used or expired a day ago go too.
	if err = s.Store.DeleteOldPasswordResets(ctx, now.Add(-24*time.Hour)); err != nil {
		return err
	}
	if err = s.Store.DeleteOldEmailTokens(ctx, now.Add(-24*time.Hour)); err != nil {
		return err
	}
	// So do sign-ups done or expired a day ago, with their emails (#18).
	if err = s.Store.DeleteOldPendingSignups(ctx, now.Add(-24*time.Hour)); err != nil {
		return err
	}
	// And the OAuth clients nobody used in a day, every 10 minutes (#110).
	if now.Sub(s.cleanedAt) >= oauthCleanEvery {
		// Tried again in 10 minutes when it fails: the mail goes on.
		s.cleanedAt = now
		n, err := s.Store.DeleteUnusedOAuthClients(ctx, now.Add(-store.OAuthClientIdle))
		if err != nil {
			s.logger().Error("delete unused oauth clients", "error", err)
		} else if n > 0 {
			s.logger().Info("deleted unused oauth clients", "count", n)
		}
	}
	if s.Mail == nil {
		return nil
	}
	for range perRound {
		now = s.now()
		email, ok, err := s.Store.ClaimDueEmail(ctx, now, now.Add(hold))
		if err != nil || !ok {
			return err
		}
		envelope := mail.Envelope{ID: email.ID, To: email.Address, ReplyTo: email.ReplyTo, Message: email.Message}
		provider := "first"
		sendErr := s.Mail.Send(ctx, envelope)
		// The second provider gets the same email, with the same Message-ID,
		// unless the address is the problem or the app is stopping.
		if sendErr != nil && s.Fallback != nil && ctx.Err() == nil && !errors.Is(sendErr, mail.ErrBadAddress) {
			s.logger().Warn("email not sent by the first provider; trying the fallback", "email_id", email.ID, "kind", email.Kind, "user_id", email.User, "error", withoutAddresses(sendErr.Error()))
			provider = "fallback"
			if fallbackErr := s.Fallback.Send(ctx, envelope); fallbackErr != nil {
				sendErr = fmt.Errorf("first provider: %w; fallback: %w", sendErr, fallbackErr)
			} else {
				sendErr = nil
			}
		}
		if sendErr == nil {
			if err = s.Store.EmailSent(ctx, email.ID, s.now()); err != nil {
				return err
			}
			// The account and the outcome, never the address or the link.
			s.logger().Info("email sent", "email_id", email.ID, "kind", email.Kind, "user_id", email.User, "provider", provider)
			continue
		}
		if ctx.Err() != nil {
			// Stopping: the claim runs out, and the email goes out after that.
			return nil
		}
		if errors.Is(sendErr, mail.ErrBadAddress) {
			if err = s.Store.GiveUpEmail(ctx, email.ID, s.now(), sendErr.Error()); err != nil {
				return err
			}
			s.logger().Error("email given up: the address isn't a plain one", "email_id", email.ID, "kind", email.Kind, "user_id", email.User)
			continue
		}
		reason := withoutAddresses(sendErr.Error())
		next := s.now().Add(backoffAfter(email.Attempts))
		if err = s.Store.EmailFailed(ctx, email.ID, next, reason); err != nil {
			return err
		}
		s.logger().Warn("email not sent; trying again later", "email_id", email.ID, "kind", email.Kind, "user_id", email.User, "attempt", email.Attempts, "retry_at", next, "error", reason)
		return nil
	}
	return nil
}

var address = regexp.MustCompile(`[^\s<>"'@]+@[^\s<>"'@]+`)

// withoutAddresses replaces email addresses in a provider's error, which often
// quotes the recipient, so the logs and the outbox keep none.
func withoutAddresses(s string) string {
	return address.ReplaceAllString(s, "[address]")
}
