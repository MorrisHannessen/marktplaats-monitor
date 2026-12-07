package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/secrets"
)

// Metrics is what /metrics reports to the monitoring (#28). Grafana's alert
// rules read it: no scraper searching, alerts or emails that pile up, a stored
// secret that no longer opens, AI checks that stand still.
type Metrics struct {
	// Scrapers counts the scrapers by state (ScraperSearching, ...), with
	// every state present, 0 when none is in it.
	Scrapers map[string]int
	// Working is how many scrapers work now, Watches how many watches are on.
	Working, Watches int
	// SearchesDay is how many searches the scrapers made in the last 24 hours,
	// -1 when the search log could not be read.
	SearchesDay int64
	// AlertWaitSeconds is how long the oldest alert the sender would send now
	// has waited, EmailWaitSeconds the same for the oldest unsent email; 0 for
	// none.
	AlertWaitSeconds, EmailWaitSeconds float64
	// EmailsFailedDay is how many emails the outbox gave up on in the last day.
	EmailsFailedDay int64
	// MailBudget is the email budget and its use (#106).
	MailBudget MailBudgetUse
	// CodeWrongHour is everyone's wrong codes in the brake's hour (#109).
	CodeWrongHour int32
	// ContactDay is the contact form's messages from signed-out visitors in
	// the day, against ContactsPerDay.
	ContactDay int32
	// AIPause is why the AI checks are paused now (AIPauseReason: budget,
	// spend_limit, bad_key or error); "" while they aren't.
	AIPause string
	// AIToday is what the scam check spent today (Amsterdam).
	AIToday ai.Usage
	// BuyerPause is why the buyer agent is paused now (budget, error,
	// spend_limit or bad_key; "" when it isn't), BuyerToday what it spent
	// today (#78).
	BuyerPause string
	BuyerToday ai.Usage
	// BuyerEventsDay counts the AI buyer's negotiation events of the last
	// 24 hours by kind (message_out, bid_out, question, state, …).
	BuyerEventsDay map[string]int64
	// Secrets says for each stored secret (by place) whether it opens. A
	// secret that isn't stored is left out.
	Secrets map[string]bool
	// Sessions counts the Marktplaats sessions by status (#75), every status
	// present; BuyerActionsDay the buyer's actions finished in the last 24
	// hours, by "kind,status".
	Sessions        map[string]int64
	BuyerActionsDay map[string]int64
	// BuyerSwitches are the buyer's switches (#83): accounts switched on,
	// stopped by their user, products paused, the stop for everyone (0 or
	// 1), and Telegram notices unsent for 15 minutes.
	BuyerSwitches db.BuyerLimitMetricsRow
	// OAuthClientsUnused is what the cap on registrations counts (#110):
	// clients from the last day nobody has used yet.
	OAuthClientsUnused int64
	// CapsHitDay counts the accounts that hit each cap (open, messages,
	// bids, spend) in the last 24 hours, every cap present.
	CapsHitDay map[string]int64
}

// BuyerCapNames are the caps of #83, in mm_buyer_caps_hit_day.
var BuyerCapNames = []string{"bids", "messages", "open", "spend"}

// Metrics gathers the metrics. It reads only, and locks nothing.
func (s *Store) Metrics(ctx context.Context, now time.Time) (Metrics, error) {
	out := Metrics{Scrapers: map[string]int{}}
	for _, state := range []string{ScraperSearching, ScraperWorking, ScraperWaiting, ScraperStandby, ScraperStopped, ScraperGone} {
		out.Scrapers[state] = 0
	}
	view, err := s.AdminScrapers(ctx, now)
	if err != nil {
		return out, err
	}
	for _, scraper := range view.Scrapers {
		out.Scrapers[scraper.State]++
	}
	out.Working, out.Watches, out.SearchesDay = view.Working, view.Products, view.SearchesDay
	if out.AlertWaitSeconds, err = s.Queries.MetricsOldestSendableAlert(ctx, now); err != nil {
		return out, err
	}
	if out.EmailWaitSeconds, err = s.Queries.MetricsOldestEmail(ctx, now); err != nil {
		return out, err
	}
	if out.EmailsFailedDay, err = s.Queries.MetricsFailedEmails(ctx, now.Add(-24*time.Hour)); err != nil {
		return out, err
	}
	if out.MailBudget, err = s.MailBudgetUsage(ctx, now); err != nil {
		return out, err
	}
	if out.CodeWrongHour, err = s.WrongCodesThisHour(ctx, now); err != nil {
		return out, err
	}
	if out.ContactDay, err = s.contactsToday(ctx, now); err != nil {
		return out, err
	}
	until, reason, _, err := s.AIPauseInfo(ctx)
	if err != nil {
		return out, err
	}
	if until.After(now) {
		out.AIPause = reason
	}
	if out.AIToday, err = s.AIUsage(ctx, ai.PurposeScam, ai.Day(now), ai.Day(now)); err != nil {
		return out, err
	}
	buyerUntil, buyerReason, _, err := s.BuyerPause(ctx)
	if err != nil {
		return out, err
	}
	if buyerUntil.After(now) {
		out.BuyerPause = buyerReason
	}
	if out.BuyerToday, err = s.AIUsage(ctx, ai.PurposeBuyer, ai.Day(now), ai.Day(now)); err != nil {
		return out, err
	}
	rows, err := s.Queries.MetricsBuyerEvents(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return out, err
	}
	out.BuyerEventsDay = map[string]int64{}
	for _, r := range rows {
		out.BuyerEventsDay[r.Kind] = r.N
	}
	if out.Secrets, err = s.secretsReadable(ctx); err != nil {
		return out, err
	}
	out.Sessions = map[string]int64{}
	for _, status := range SessionStatuses {
		out.Sessions[status] = 0
	}
	sessions, err := s.Queries.MarktplaatsSessionCounts(ctx)
	if err != nil {
		return out, err
	}
	for _, row := range sessions {
		out.Sessions[row.Status] = row.N
	}
	actions, err := s.Queries.BuyerActionCounts(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return out, err
	}
	out.BuyerActionsDay = map[string]int64{}
	for _, row := range actions {
		out.BuyerActionsDay[row.Kind+","+row.Status] = row.N
	}
	if out.BuyerSwitches, err = s.Queries.BuyerLimitMetrics(ctx, now.Add(-15*time.Minute)); err != nil {
		return out, err
	}
	if out.OAuthClientsUnused, err = s.Queries.CountUnusedOAuthClients(ctx, now.Add(-OAuthClientIdle)); err != nil {
		return out, err
	}
	hits, err := s.Queries.CapsHitDay(ctx, now.Add(-24*time.Hour))
	if err != nil {
		return out, err
	}
	out.CapsHitDay = map[string]int64{}
	for _, name := range BuyerCapNames {
		out.CapsHitDay[name] = 0
	}
	for _, row := range hits {
		out.CapsHitDay[row.Cap] = row.Hits
	}
	return out, nil
}

// secretsReadable says for each stored secret whether this server's keys open
// it, without the row locks the startup check and reseal take.
func (s *Store) secretsReadable(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	creds, err := s.Credentials()
	if err != nil {
		return out, err
	}
	if creds.State != TokenNone {
		out[PlaceTelegramToken] = creds.State == TokenSaved
	}
	state, _, err := s.AIKeyState(ctx)
	if err != nil {
		return out, err
	}
	if state != AIKeyNone {
		out[PlaceAIKey] = state == AIKeySaved
	}
	account, err := s.Queries.MarktplaatsAccount(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return out, err
	default:
		_, err = s.Keys.Open(PlaceMarktplaatsTokens, account.Secret)
		if errors.Is(err, secrets.ErrNoKey) {
			return out, err
		}
		out[PlaceMarktplaatsTokens] = err == nil
	}
	return out, s.sessionsReadable(ctx, out)
}
