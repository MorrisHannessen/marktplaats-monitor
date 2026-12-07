package metrics

import (
	"strings"
	"testing"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/store"
)

func TestFormatMetrics(t *testing.T) {
	out := formatMetrics(store.Metrics{
		Scrapers:         map[string]int{store.ScraperWorking: 2, store.ScraperGone: 1},
		Working:          2,
		Watches:          5,
		SearchesDay:      -1,
		AlertWaitSeconds: 61.6,
		AIPause:          "budget",
		AIToday:          ai.Usage{Calls: 412, Cost: 410_000, Reserved: 3_000},
		BuyerPause:       "error",
		BuyerToday:       ai.Usage{Calls: 7, Cost: 2_500},
		BuyerEventsDay:   map[string]int64{"message_out": 3, "reason": 2},
		Secrets:          map[string]bool{store.PlaceTelegramToken: false, store.PlaceAIKey: true},
		MailBudget:       store.MailBudgetUse{Budget: store.MailBudget{Hour: 40, Day: 90}, HourSent: 7, DaySent: 31, DayRefused: 2, DayAlertsHeld: 5},
		CodeWrongHour:    12,
		ContactDay:       3,
	}, 1_150_000, 1_000_000)
	for _, line := range []string{
		"# TYPE mm_scrapers gauge",
		`mm_scrapers{state="gone"} 1`,
		`mm_scrapers{state="working"} 2`,
		"mm_scrapers_working 2",
		"mm_watches_on 5",
		"mm_searches_day -1",
		"mm_alerts_pending_oldest_seconds 62",
		"mm_emails_pending_oldest_seconds 0",
		"mm_mail_budget_hour 40",
		"mm_mail_budget_day 90",
		"mm_emails_counted_hour 7",
		"mm_emails_counted_day 31",
		"mm_mail_budget_refused_day 2",
		"mm_mail_alerts_held_day 5",
		"mm_code_wrong_hour 12",
		"mm_code_wrong_hour_max 5000",
		"mm_contact_day 3",
		"mm_contact_day_max 30",
		// Every reason, each time, so a rule on one reason resolves when another starts.
		`mm_ai_paused{reason="bad_key"} 0`,
		`mm_ai_paused{reason="budget"} 1`,
		`mm_ai_paused{reason="error"} 0`,
		`mm_ai_paused{reason="spend_limit"} 0`,
		`mm_ai_spent_today_usd{purpose="scam"} 0.413000`,
		`mm_ai_budget_usd{purpose="scam"} 1.150000`,
		`mm_ai_calls_today{purpose="scam"} 412`,
		`mm_ai_spent_today_usd{purpose="buyer"} 0.002500`,
		`mm_ai_budget_usd{purpose="buyer"} 1.000000`,
		`mm_ai_calls_today{purpose="buyer"} 7`,
		`mm_ai_buyer_paused{reason="error"} 1`,
		`mm_ai_buyer_paused{reason="budget"} 0`,
		`mm_buyer_ai_events_day{kind="message_out"} 3`,
		`mm_buyer_ai_events_day{kind="bid_out"} 0`,
		`mm_buyer_ai_events_day{kind="reason"} 2`,
		`mm_secret_readable{place="ai_credentials.api_key"} 1`,
		`mm_secret_readable{place="telegram_credentials.bot_token"} 0`,
	} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("no %q in\n%s", line, out)
		}
	}
	// Prometheus refuses a sample of a metric before its TYPE line, and states
	// come in a fixed order, so the answer doesn't change between scrapes.
	if strings.Index(out, `mm_scrapers{state="gone"}`) > strings.Index(out, `mm_scrapers{state="working"}`) {
		t.Error("states aren't sorted")
	}
}

func TestHashStatsMetrics(t *testing.T) {
	out := formatHashStats(store.HashStats{Waits: 7, Busy: 2, Waiting: 1})
	for _, want := range []string{
		"# TYPE mm_password_hash_waits_total counter\nmm_password_hash_waits_total 7\n",
		"# TYPE mm_password_hash_busy_total counter\nmm_password_hash_busy_total 2\n",
		"# TYPE mm_password_hash_waiting gauge\nmm_password_hash_waiting 1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
