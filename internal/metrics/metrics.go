// Package metrics answers /metrics for the monitoring (#28).
package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer/sender"
	"marktplaats-monitor/internal/clientfetch"
	"marktplaats-monitor/internal/store"
)

// Handler answers /metrics in Prometheus' text format, for the
// monitoring's Prometheus (#28). It runs on a listener of its own
// (METRICS_ADDR), never through Caddy. When a database can't be read it answers
// 500, so Prometheus counts the app as down and "Geen gegevens van de app" fires.
// scamBudget and buyerBudget are the daily budgets in millionths of a dollar.
func Handler(st *store.Store, scamBudget, buyerBudget int64) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		m, err := st.Metrics(ctx, time.Now())
		if err != nil {
			slog.Error("metrics", "error", err)
			http.Error(w, "metrics unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(formatMetrics(m, scamBudget, buyerBudget) + formatHashStats(store.CurrentHashStats()) + sender.FormatMetrics() + clientfetch.FormatMetrics()))
	})
	return mux
}

// aiPauseReasons are the reasons of mm_ai_paused, each written every time.
var aiPauseReasons = []string{"bad_key", "budget", "error", "spend_limit"}

// buyerEventKinds are the kinds of mm_buyer_ai_events_day written every time.
var buyerEventKinds = []string{"bid_out", "message_out", "question", "state"}

func formatMetrics(m store.Metrics, scamBudget, buyerBudget int64) string {
	var b strings.Builder
	gauge := func(name, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	}
	gauge("mm_scrapers", "Scrapers by what they are doing, as on the Scrapers admin page.")
	states := make([]string, 0, len(m.Scrapers))
	for state := range m.Scrapers {
		states = append(states, state)
	}
	slices.Sort(states)
	for _, state := range states {
		fmt.Fprintf(&b, "mm_scrapers{state=%q} %d\n", state, m.Scrapers[state])
	}
	gauge("mm_scrapers_working", "Scrapers that work now; the others stand by, are stopped or are gone.")
	fmt.Fprintf(&b, "mm_scrapers_working %d\n", m.Working)
	gauge("mm_watches_on", "Watches that are switched on.")
	fmt.Fprintf(&b, "mm_watches_on %d\n", m.Watches)
	gauge("mm_searches_day", "Searches the scrapers made in the last 24 hours; -1 when the search log can't be read.")
	fmt.Fprintf(&b, "mm_searches_day %d\n", m.SearchesDay)
	gauge("mm_alerts_pending_oldest_seconds", "How long the oldest alert that can be sent has waited; 0 for none.")
	fmt.Fprintf(&b, "mm_alerts_pending_oldest_seconds %.0f\n", m.AlertWaitSeconds)
	gauge("mm_emails_pending_oldest_seconds", "How long the oldest unsent email has waited; 0 for none.")
	fmt.Fprintf(&b, "mm_emails_pending_oldest_seconds %.0f\n", m.EmailWaitSeconds)
	gauge("mm_emails_failed_day", "Emails the outbox gave up on in the last 24 hours.")
	fmt.Fprintf(&b, "mm_emails_failed_day %d\n", m.EmailsFailedDay)
	gauge("mm_mail_budget_hour", "How many emails the app may queue in an hour (MAIL_BUDGET_HOUR); 0 for no budget.")
	fmt.Fprintf(&b, "mm_mail_budget_hour %d\n", m.MailBudget.Budget.Hour)
	gauge("mm_mail_budget_day", "How many emails the app may queue in 24 hours (MAIL_BUDGET_DAY); 0 for no budget.")
	fmt.Fprintf(&b, "mm_mail_budget_day %d\n", m.MailBudget.Budget.Day)
	gauge("mm_emails_counted_hour", "Emails queued this hour, counted against the budget.")
	fmt.Fprintf(&b, "mm_emails_counted_hour %d\n", m.MailBudget.HourSent)
	gauge("mm_emails_counted_day", "Emails queued in the last 24 hours, counted against the budget.")
	fmt.Fprintf(&b, "mm_emails_counted_day %d\n", m.MailBudget.DaySent)
	gauge("mm_mail_budget_refused_day", "Requests refused in the last 24 hours because the email budget was used up.")
	fmt.Fprintf(&b, "mm_mail_budget_refused_day %d\n", m.MailBudget.DayRefused)
	gauge("mm_mail_alerts_held_day", "Alert emails held back in the last 24 hours, because alerts may use half the email budget.")
	fmt.Fprintf(&b, "mm_mail_alerts_held_day %d\n", m.MailBudget.DayAlertsHeld)
	gauge("mm_code_wrong_hour", "Wrong sign-in and sign-up codes from everyone in the last hour; at mm_code_wrong_hour_max only networks with a recent sign-in may still try.")
	fmt.Fprintf(&b, "mm_code_wrong_hour %d\n", m.CodeWrongHour)
	gauge("mm_code_wrong_hour_max", "The brake on everyone's wrong codes in an hour.")
	fmt.Fprintf(&b, "mm_code_wrong_hour_max %d\n", store.WrongCodesPerHour)
	gauge("mm_contact_day", "Contact form messages in the last 24 hours.")
	fmt.Fprintf(&b, "mm_contact_day %d\n", m.ContactDay)
	gauge("mm_contact_day_max", "The contact form's cap on messages from signed-out visitors in 24 hours.")
	fmt.Fprintf(&b, "mm_contact_day_max %d\n", store.ContactsPerDay)
	gauge("mm_ai_paused", "1 while the AI scam checks are paused, by why: budget (the daily budget is used up), spend_limit (OpenAI's limit or credit), bad_key (OpenAI refused the key) or error (another failure).")
	for _, reason := range aiPauseReasons {
		fmt.Fprintf(&b, "mm_ai_paused{reason=%q} %d\n", reason, boolMetric(m.AIPause == reason))
	}
	gauge("mm_ai_spent_today_usd", "Dollars the AI spent today (Amsterdam), calls still running included.")
	fmt.Fprintf(&b, "mm_ai_spent_today_usd{purpose=\"scam\"} %.6f\n", float64(m.AIToday.Cost+m.AIToday.Reserved)/1e6)
	fmt.Fprintf(&b, "mm_ai_spent_today_usd{purpose=\"buyer\"} %.6f\n", float64(m.BuyerToday.Cost+m.BuyerToday.Reserved)/1e6)
	gauge("mm_ai_budget_usd", "The AI's daily budget in dollars: AI_DAILY_BUDGET_USD for the scam check, AI_BUYER_DAILY_BUDGET_USD for the buyer.")
	fmt.Fprintf(&b, "mm_ai_budget_usd{purpose=\"scam\"} %.6f\n", float64(scamBudget)/1e6)
	fmt.Fprintf(&b, "mm_ai_budget_usd{purpose=\"buyer\"} %.6f\n", float64(buyerBudget)/1e6)
	gauge("mm_ai_calls_today", "Calls to OpenAI today (Amsterdam).")
	fmt.Fprintf(&b, "mm_ai_calls_today{purpose=\"scam\"} %d\n", m.AIToday.Calls)
	fmt.Fprintf(&b, "mm_ai_calls_today{purpose=\"buyer\"} %d\n", m.BuyerToday.Calls)
	gauge("mm_ai_buyer_paused", "1 while the AI buyer is paused, by why: budget (its own daily budget is used up) or error, and spend_limit or bad_key, which it shares with the scam check (#78).")
	for _, reason := range aiPauseReasons {
		fmt.Fprintf(&b, "mm_ai_buyer_paused{reason=%q} %d\n", reason, boolMetric(m.BuyerPause == reason))
	}
	gauge("mm_buyer_ai_events_day", "What the AI buyer did in the last 24 hours, by kind of negotiation event: message_out, bid_out, question and state always, others when they happened (#78).")
	kinds := slices.Clone(buyerEventKinds)
	for kind := range m.BuyerEventsDay {
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	slices.Sort(kinds)
	for _, kind := range kinds {
		fmt.Fprintf(&b, "mm_buyer_ai_events_day{kind=%q} %d\n", kind, m.BuyerEventsDay[kind])
	}
	gauge("mm_secret_readable", "1 when a stored secret opens with this server's app key, 0 when it doesn't; a secret that isn't stored is left out.")
	places := make([]string, 0, len(m.Secrets))
	for place := range m.Secrets {
		places = append(places, place)
	}
	slices.Sort(places)
	for _, place := range places {
		fmt.Fprintf(&b, "mm_secret_readable{place=%q} %d\n", place, boolMetric(m.Secrets[place]))
	}
	gauge("mm_buyer_sessions", "Marktplaats sessions of the AI buyer by status: ok, needs_login, blocked, challenged or rate_limited (#75).")
	for _, status := range store.SessionStatuses {
		fmt.Fprintf(&b, "mm_buyer_sessions{status=%q} %d\n", status, m.Sessions[status])
	}
	gauge("mm_buyer_actions_day", "The AI buyer's actions on Marktplaats finished in the last 24 hours, by kind and status.")
	actions := make([]string, 0, len(m.BuyerActionsDay))
	for key := range m.BuyerActionsDay {
		actions = append(actions, key)
	}
	slices.Sort(actions)
	for _, key := range actions {
		kind, status, _ := strings.Cut(key, ",")
		fmt.Fprintf(&b, "mm_buyer_actions_day{kind=%q,status=%q} %d\n", kind, status, m.BuyerActionsDay[key])
	}
	sw := m.BuyerSwitches
	gauge("mm_oauth_clients_unused", "OAuth clients from the last day nobody has used yet; registration stops at 1,000 (#110).")
	fmt.Fprintf(&b, "mm_oauth_clients_unused %d\n", m.OAuthClientsUnused)
	gauge("mm_buyer_accounts_enabled", "Accounts an admin switched the AI buyer on for (#83).")
	fmt.Fprintf(&b, "mm_buyer_accounts_enabled %d\n", sw.Enabled)
	gauge("mm_buyer_stopped", "The AI buyer's stops (#83): accounts their user stopped, products paused, and the admin's stop for everyone (0 or 1).")
	fmt.Fprintf(&b, "mm_buyer_stopped{scope=\"account\"} %d\n", sw.Stopped)
	fmt.Fprintf(&b, "mm_buyer_stopped{scope=\"all\"} %d\n", sw.StoppedAll)
	fmt.Fprintf(&b, "mm_buyer_stopped{scope=\"product\"} %d\n", sw.ProductsPaused)
	gauge("mm_buyer_notices_late", "Telegram notices of the AI buyer (a stop, a cap, a changed max) unsent for 15 minutes (#83).")
	fmt.Fprintf(&b, "mm_buyer_notices_late %d\n", sw.NoticesLate)
	gauge("mm_buyer_caps_hit_day", "Accounts that hit a cap of the AI buyer in the last 24 hours, by cap: open, messages, bids or spend (#83).")
	for _, name := range store.BuyerCapNames {
		fmt.Fprintf(&b, "mm_buyer_caps_hit_day{cap=%q} %d\n", name, m.CapsHitDay[name])
	}
	return b.String()
}

// formatHashStats is the password-hash limiter of this web process
// (store.AcquireHash): a flood of sign-ins or sign-ups shows as waits, and as
// 503s once the queue is full (#92).
func formatHashStats(s store.HashStats) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# HELP mm_password_hash_waits_total Requests that waited for a password-hash slot.\n# TYPE mm_password_hash_waits_total counter\n")
	fmt.Fprintf(&b, "mm_password_hash_waits_total %d\n", s.Waits)
	fmt.Fprintf(&b, "# HELP mm_password_hash_busy_total Requests answered 503 because no password-hash slot came free in time.\n# TYPE mm_password_hash_busy_total counter\n")
	fmt.Fprintf(&b, "mm_password_hash_busy_total %d\n", s.Busy)
	fmt.Fprintf(&b, "# HELP mm_password_hash_waiting Requests that wait for a password-hash slot now.\n# TYPE mm_password_hash_waiting gauge\n")
	fmt.Fprintf(&b, "mm_password_hash_waiting %d\n", s.Waiting)
	return b.String()
}

func boolMetric(b bool) int {
	if b {
		return 1
	}
	return 0
}
