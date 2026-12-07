package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/store"
)

// alertsPerEmail is the most deals one alert email carries; the rest come in
// the next one, AlertEmailGap later.
const alertsPerEmail = 10

// AlertMailer emails the alerts of the accounts that turned email alerts on
// (#33, store/alert_email.go): one email with the new deals of an account at
// most every store.AlertEmailGap, through the outbox. Every web copy runs
// one; a lock lets one at a time work.
type AlertMailer struct {
	Store *store.Store
	// Site is APP_URL, for the link to turn the emails off.
	Site     string
	Now      func() time.Time
	Interval time.Duration
	Logger   *slog.Logger
}

func (m *AlertMailer) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *AlertMailer) logger() *slog.Logger {
	if m.Logger != nil {
		return m.Logger
	}
	return slog.Default()
}

// Run emails alerts until ctx ends, every 30 seconds by default.
func (m *AlertMailer) Run(ctx context.Context) {
	interval := m.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	for ctx.Err() == nil {
		if err := m.SendDue(ctx); err != nil && ctx.Err() == nil {
			m.logger().Error("email alerts", "error", err)
		}
		if marktplaats.WaitContext(ctx, interval) != nil {
			return
		}
	}
}

// SendDue queues the alert emails that are due, unless another web copy is
// doing so. While email is off it does nothing.
func (m *AlertMailer) SendDue(ctx context.Context) error {
	if m.Store.MailOff {
		return nil
	}
	_, err := m.Store.WithAlertMailerLock(ctx, func() error {
		now := m.now()
		accounts, err := m.Store.AccountsToEmail(ctx, now)
		if err != nil {
			return err
		}
		var errs []error
		for _, account := range accounts {
			if err := m.sendAccount(ctx, account, now); err != nil {
				errs = append(errs, fmt.Errorf("account %s: %w", account.ID, err))
			}
		}
		return errors.Join(errs...)
	})
	return err
}

// sendAccount queues one email with the new deals of account. A pending alert
// waits for Telegram when the account has a chat, for store.AlertTelegramWait;
// then it is checked here and emailed, and stays pending for Telegram. Without
// a chat it is checked here like the Telegram sender does, and finished. A
// product that fails is left out, not the whole account.
func (m *AlertMailer) sendAccount(ctx context.Context, account store.EmailAccount, now time.Time) error {
	alerts, err := m.Store.AlertsToEmail(ctx, account, now)
	if err != nil || len(alerts) == 0 {
		return err
	}
	var order []string
	byWatch := map[string][]store.AlertToEmail{}
	for _, a := range alerts {
		if _, ok := byWatch[a.WatchID]; !ok {
			order = append(order, a.WatchID)
		}
		byWatch[a.WatchID] = append(byWatch[a.WatchID], a)
	}
	lang := account.Lang
	var items []mail.AlertItem
	var done []store.EmailedAlert
	var errs []error
	for _, id := range order {
		watch := m.Store.ForWatch(id)
		cfg, revision, err := watch.LoadSettings(config.Config{})
		if err != nil {
			errs = append(errs, fmt.Errorf("watch %s: %w", id, err))
			continue
		}
		if revision == 0 {
			continue
		}
		alerted := map[string]bool{}
		for _, a := range byWatch[id] {
			alerted[a.Product.ID] = true
		}
		assessed, err := assessAlerted(ctx, watch, cfg, alerted, lang, now)
		if err != nil {
			errs = append(errs, fmt.Errorf("watch %s: %w", id, err))
			continue
		}
		for _, a := range byWatch[id] {
			if len(items) == alertsPerEmail {
				break
			}
			waited := now.Sub(time.UnixMilli(a.CreatedMS)) >= store.AlertTelegramWait
			if a.Pending && account.HasChat && !waited {
				continue
			}
			d := assessed[a.Product.ID]
			finish := ""
			if a.Pending {
				// Without a chat the email delivers it; with one, Telegram
				// still may, so it stays pending.
				gone := alertGone(cfg, a.Alert, d, now)
				switch {
				case gone && !account.HasChat:
					done = append(done, store.EmailedAlert{WatchID: id, EventID: a.EventID, Finish: "cancelled"})
					continue
				case gone:
					done = append(done, store.EmailedAlert{WatchID: id, EventID: a.EventID})
					continue
				case !account.HasChat:
					finish = "sent"
				}
			}
			risk, err := alertRisk(ctx, watch, a.Alert, d, lang)
			if err != nil {
				errs = append(errs, fmt.Errorf("watch %s: %w", id, err))
				break
			}
			items = append(items, alertItem(lang, cfg, a.Alert, d, risk))
			done = append(done, store.EmailedAlert{WatchID: id, EventID: a.EventID, Finish: finish})
		}
	}
	if len(done) == 0 {
		return errors.Join(errs...)
	}
	var message *mail.Message
	if len(items) > 0 {
		m := mail.AlertDigest(lang, items, m.Site)
		message = &m
	}
	return errors.Join(append(errs, m.Store.SendAlertEmail(ctx, account, message, done, now))...)
}

// alertItem is one deal of an alert email, in lang.
func alertItem(lang i18n.Lang, cfg config.Config, a store.Alert, d deals.Deal, risk scam.ScamCheck) mail.AlertItem {
	p := a.Current
	item := mail.AlertItem{Query: cfg.Search.Query, Reason: alertReason(cfg, a.EventID, lang), Title: p.Title, URL: p.URL, Where: p.City}
	switch {
	case p.PriceCents != nil && p.PriceType == "FIXED":
		item.Price = i18n.T(lang, "alert.price.asking", i18n.Euro(lang, *p.PriceCents))
	case p.PriceCents != nil && p.PriceType == "MIN_BID":
		item.Price = i18n.T(lang, "alert.price.bids_from", i18n.Euro(lang, *p.PriceCents))
	default:
		item.Price = p.PriceLabel()
	}
	if d.MedianCents != nil && d.Bid == nil {
		item.Compared = i18n.T(lang, "alert.price.similar", i18n.Euro(lang, *d.MedianCents))
	}
	level := "alert.level." + risk.Level
	if risk.Level != "likely" && risk.Level != "possible" {
		level = "alert.level.none"
	}
	item.Risk = fmt.Sprintf("%s · %d%%", i18n.T(lang, level), risk.Percent)
	item.Where = strings.TrimSpace(item.Where)
	return item
}
