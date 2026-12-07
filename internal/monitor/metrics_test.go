package monitor

import (
	"math"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// The metrics the monitoring's alert rules read (#28).
func TestMetrics(t *testing.T) {
	m := testManager(t)
	now := time.Now()
	got, err := m.Store.Metrics(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Scrapers) != 6 || got.AlertWaitSeconds != 0 || got.EmailWaitSeconds != 0 || got.EmailsFailedDay != 0 || got.AIPause != "" || len(got.Secrets) != 0 {
		t.Fatalf("an empty app: %+v", got)
	}

	// An alert that can be sent counts from when it was queued.
	admin := testAdmin(t, m.Store)
	linkChat(t, m.Store, admin.ID, 456)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	queued := now.Add(-20 * time.Minute)
	if r := mustRecord(t, m.Store, []marktplaats.Product{sample("m1", 20000)}, c, queued); r.Queued != 1 {
		t.Fatal(r)
	}
	execSQL(t, m.Store, `UPDATE alerts SET created_at = $1`, queued)
	if got, err = m.Store.Metrics(t.Context(), now); err != nil || math.Abs(got.AlertWaitSeconds-1200) > 1 {
		t.Fatalf("with a chat: %+v, %v", got, err)
	}
	// Without a chat it waits by design, and doesn't count.
	execSQL(t, m.Store, `DELETE FROM telegram_chats`)
	if got, err = m.Store.Metrics(t.Context(), now); err != nil || got.AlertWaitSeconds != 0 {
		t.Fatalf("without a chat: %+v, %v", got, err)
	}

	// An unsent email counts from when it was queued; one that gave up counts
	// for a day.
	execSQL(t, m.Store, `INSERT INTO emails (user_id, address, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at)
		VALUES ($1, 'a@example.com', 'password_reset', 's', 't', 'h', $2, $3, $2)`, admin.ID, now.Add(-5*time.Minute), now.Add(time.Hour))
	execSQL(t, m.Store, `INSERT INTO emails (user_id, address, kind, subject, text_body, html_body, created_at, expires_at, next_attempt_at, failed_at)
		VALUES ($1, 'a@example.com', 'password_reset', '', '', '', $2, $3, $2, $2)`, admin.ID, now.Add(-time.Hour), now.Add(time.Hour))
	execSQL(t, m.Store, `UPDATE app_state SET openai_paused_until = $1, openai_pause_reason = 'error', openai_last_error = 'OpenAI HTTP 500'`, now.Add(time.Hour))
	setBotToken(t, m.Store, "123:FAKE_TOKEN")
	if got, err = m.Store.Metrics(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if math.Abs(got.EmailWaitSeconds-300) > 1 || got.EmailsFailedDay != 1 || got.AIPause != "error" || !got.Secrets[store.PlaceTelegramToken] || len(got.Secrets) != 1 {
		t.Fatalf("%+v", got)
	}

	// A token sealed with a key this server doesn't have reads as 0.
	execSQL(t, m.Store, `UPDATE telegram_credentials SET bot_token_sealed = set_byte(bot_token_sealed, 20, get_byte(bot_token_sealed, 20) # 1)`)
	if got, err = m.Store.Metrics(t.Context(), now); err != nil || got.Secrets[store.PlaceTelegramToken] {
		t.Fatalf("unreadable: %+v, %v", got, err)
	}
}
