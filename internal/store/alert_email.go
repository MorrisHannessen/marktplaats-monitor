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

// Alerts by email (#33, 00019_email_alerts.sql). An account can get its
// alerts by email, next to Telegram or instead of it. The scrapers queue the
// same alerts either way; an email carries the new ones of an account at most
// every AlertEmailGap (monitor/alert_mail.go). With a Telegram chat linked, an
// email carries what Telegram sent, which checked each alert first; without
// one, the email's sender checks them and finishes them.
const (
	AlertEmailGap = 10 * time.Minute
	// AlertEmailMaxAge: older alerts are never emailed.
	AlertEmailMaxAge = 24 * time.Hour
	// AlertTelegramWait: how long an email waits for Telegram to send a
	// pending alert first. Past it Telegram may be down or waiting; the
	// email takes the alert and leaves it pending for Telegram.
	AlertTelegramWait = 10 * time.Minute
	// alertEmailLifetime: an alert email the outbox couldn't send by then
	// is dropped; a deal that old is gone, and the address may have changed.
	alertEmailLifetime = time.Hour
)

// AlertSettings is where an account's alerts go.
type AlertSettings struct {
	Email    bool `json:"email"`
	Telegram bool `json:"telegram"`
}

// AlertSettingsOf returns where user's alerts go.
func (s *Store) AlertSettingsOf(ctx context.Context, user string) (AlertSettings, error) {
	row, err := s.Queries.UserAlertSettings(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return AlertSettings{}, ErrNoAccount
	}
	return AlertSettings{Email: row.AlertEmail, Telegram: row.HasChat}, err
}

// SetAlertEmail turns email alerts on or off. On turns alerts on for the
// account's products with a maximum price, as linking Telegram does. Off
// without a Telegram chat turns them off and cancels what waits, as
// unlinking does. While email is off (MAIL_ENABLED=false) on is ErrMailOff.
func (s *Store) SetAlertEmail(ctx context.Context, user string, on bool, now time.Time) (AlertSettings, error) {
	if on && s.MailOff {
		return AlertSettings{}, ErrMailOff
	}
	var out AlertSettings
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		row, err := q.UserAlertSettings(ctx, user)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAccount
		}
		if err != nil {
			return err
		}
		out = AlertSettings{Email: on, Telegram: row.HasChat}
		// As it is already: nothing changes, nothing waiting is dropped.
		if row.AlertEmail == on {
			return nil
		}
		if err := q.SetAlertEmail(ctx, db.SetAlertEmailParams{ID: user, AlertEmail: on, Now: now}); err != nil {
			return err
		}
		switch {
		case on:
			return q.TurnAlertsOnForUser(ctx, &user)
		case !row.HasChat:
			if err := q.TurnAlertsOffForUser(ctx, &user); err != nil {
				return err
			}
			return q.CancelPendingAlertsOfUser(ctx, db.CancelPendingAlertsOfUserParams{FinishedAt: &now, UserID: &user})
		}
		return nil
	})
	return out, err
}

// EmailAccount is an account with alerts to email.
type EmailAccount struct {
	ID, Email string
	Lang      i18n.Lang
	Since     time.Time
	// HasChat: a Telegram chat checks a pending alert first.
	HasChat bool
}

// AccountsToEmail returns the accounts with alerts to email now.
func (s *Store) AccountsToEmail(ctx context.Context, now time.Time) ([]EmailAccount, error) {
	rows, err := s.Queries.AccountsToEmailAlerts(ctx, db.AccountsToEmailAlertsParams{SentBefore: timePtr(now.Add(-AlertEmailGap)), Now: &now, Oldest: now.Add(-AlertEmailMaxAge), TelegramBefore: now.Add(-AlertTelegramWait)})
	if err != nil {
		return nil, err
	}
	out := make([]EmailAccount, 0, len(rows))
	for _, row := range rows {
		a := EmailAccount{ID: row.ID, Email: row.Email, Lang: parseLang(row.Language), HasChat: row.HasChat}
		if row.AlertEmailSince != nil {
			a.Since = *row.AlertEmailSince
		}
		out = append(out, a)
	}
	return out, nil
}

// AlertToEmail is an alert no email carried yet.
type AlertToEmail struct {
	Alert
	WatchID string
	// Pending: Telegram hasn't sent it (yet).
	Pending bool
}

// AlertsToEmail returns account's alerts that no email carried yet, oldest
// first, with their listings. One whose listing is gone is marked emailed.
func (s *Store) AlertsToEmail(ctx context.Context, account EmailAccount, now time.Time) ([]AlertToEmail, error) {
	rows, err := s.Queries.AlertsToEmail(ctx, db.AlertsToEmailParams{UserID: &account.ID, Now: &now, Since: account.Since, Oldest: now.Add(-AlertEmailMaxAge), TelegramBefore: now.Add(-AlertTelegramWait)})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ItemID)
	}
	found, err := s.loadProducts(ctx, ids, true)
	if err != nil {
		return nil, err
	}
	out := []AlertToEmail{}
	for _, row := range rows {
		p, ok := found[row.ItemID]
		if !ok {
			if err := s.Queries.MarkAlertEmailed(ctx, db.MarkAlertEmailedParams{WatchID: row.WatchID, EventKey: row.EventKey, Now: &now}); err != nil {
				return nil, err
			}
			continue
		}
		current := withWatchView(p, row.CurrentPriceCents, row.CurrentPriceType, row.CurrentDistanceM)
		alerted := current
		alerted.PriceCents, alerted.PriceType = row.PriceCents, row.PriceType
		out = append(out, AlertToEmail{
			Alert:   Alert{EventID: row.EventKey, Product: alerted, Current: current, SearchKey: row.SearchKey, CreatedMS: row.CreatedAt.UnixMilli()},
			WatchID: row.WatchID, Pending: row.State == "pending",
		})
	}
	return out, nil
}

// EmailedAlert is an alert an email dealt with: Finish is "sent" or
// "cancelled" for a pending one without a Telegram chat, "" otherwise.
type EmailedAlert struct {
	WatchID, EventID, Finish string
}

// SendAlertEmail queues the alert email m for account, and marks the alerts
// done, in one transaction. A nil m queues nothing: every alert was
// cancelled. Without room in the email budget for alerts (#106) it queues and
// marks nothing, and the account waits AlertEmailGap as after an email: its
// alerts stay for the next one. Pending ones only email delivers that will be
// past AlertEmailMaxAge by then are cancelled, so none waits forever.
func (s *Store) SendAlertEmail(ctx context.Context, account EmailAccount, m *mail.Message, done []EmailedAlert, now time.Time) error {
	if m != nil {
		room, err := s.MailBudgetRoom(ctx, MailAlerts, now)
		if err != nil {
			return err
		}
		if !room {
			return s.holdAlertEmail(ctx, account, now)
		}
	}
	err := s.sendAlertEmail(ctx, account, m, done, now)
	if errors.Is(err, ErrMailBudget) {
		// The budget filled after the question: held as without room.
		return s.holdAlertEmail(ctx, account, now)
	}
	return err
}

// alertHoldMargin: a held alert email is tried again after AlertEmailGap,
// and the mailer's round and its work come on top.
const alertHoldMargin = 2 * AlertEmailGap

// holdAlertEmail is SendAlertEmail without room in the budget: the account
// waits AlertEmailGap, and its pending alerts that only email delivers and
// that will be too old by the next try are cancelled. The user's row first,
// as turning alert emails off locks it before the alerts.
func (s *Store) holdAlertEmail(ctx context.Context, account EmailAccount, now time.Time) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.AlertEmailSent(ctx, db.AlertEmailSentParams{ID: account.ID, Now: &now}); err != nil {
			return err
		}
		settings, err := q.UserAlertSettings(ctx, account.ID)
		if err != nil || !settings.AlertEmail {
			return err
		}
		before := now.Add(-AlertEmailMaxAge + alertHoldMargin)
		return q.CancelHeldEmailAlerts(ctx, db.CancelHeldEmailAlertsParams{UserID: &account.ID, Before: before, Now: &now})
	})
}

// sendAlertEmail is SendAlertEmail's transaction.
func (s *Store) sendAlertEmail(ctx context.Context, account EmailAccount, m *mail.Message, done []EmailedAlert, now time.Time) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		// Turned off while the email was put together: nothing goes out.
		settings, err := q.UserAlertSettings(ctx, account.ID)
		if err != nil || !settings.AlertEmail {
			return err
		}
		for _, a := range done {
			if err := q.MarkAlertEmailed(ctx, db.MarkAlertEmailedParams{WatchID: a.WatchID, EventKey: a.EventID, Now: &now}); err != nil {
				return err
			}
			if a.Finish != "" {
				if err := q.FinishAlert(ctx, db.FinishAlertParams{WatchID: a.WatchID, EventKey: a.EventID, State: a.Finish, FinishedAt: &now}); err != nil {
					return err
				}
			}
		}
		if m == nil {
			return nil
		}
		if err := q.AlertEmailSent(ctx, db.AlertEmailSentParams{ID: account.ID, Now: &now}); err != nil {
			return err
		}
		return s.queueEmail(ctx, q, account.ID, account.Email, mail.KindAlert, *m, now, now.Add(alertEmailLifetime))
	})
}

// WithAlertMailerLock runs fn unless another web copy emails alerts now.
func (s *Store) WithAlertMailerLock(ctx context.Context, fn func() error) (bool, error) {
	return s.withConnectionLock(ctx, (*db.Queries).TryLockAlertMailer, (*db.Queries).UnlockAlertMailer, fn)
}

// UpdatesSince is when user's agent last asked what's new, or zero.
func (s *Store) UpdatesSince(ctx context.Context, user string) (time.Time, error) {
	at, err := s.Queries.UpdatesSeen(ctx, user)
	if err != nil || at == nil {
		return time.Time{}, err
	}
	return *at, nil
}

// SetUpdatesSeen records that user's agent asked what's new at now.
func (s *Store) SetUpdatesSeen(ctx context.Context, user string, now time.Time) error {
	return s.Queries.SetUpdatesSeen(ctx, db.SetUpdatesSeenParams{ID: user, Now: &now})
}
