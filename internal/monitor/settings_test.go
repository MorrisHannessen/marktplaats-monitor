package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

func TestSettingsPersistenceAndRevisionConflict(t *testing.T) {
	m := testManager(t)
	s := m.Store
	view := mustView(t, m)
	cfg := view.Config
	cfg.Search.Query = "steam deck"
	cfg.Notifications.MaxPrice = ptr(marktplaats.Money(24999))
	cfg.Monitor.IntervalSeconds = 600
	next, err := m.Update(cfg, view.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Update(view.Config, view.Revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale write accepted", err)
	}
	cfg.Monitor.IntervalSeconds = 1
	if _, err = m.Update(cfg, next.Revision); err == nil {
		t.Fatal("invalid interval accepted")
	}
	if mustView(t, m).Config.Monitor.IntervalSeconds != 600 {
		t.Fatal("failed write changed state")
	}
	// Another web copy, or a restart, reads the same settings.
	restored, err := NewManager(reopen(t, s))
	if err != nil {
		t.Fatal(err)
	}
	got := mustView(t, restored)
	if got.Config.Search.Query != "steam deck" || *got.Config.Notifications.MaxPrice != 24999 || got.Revision != next.Revision {
		t.Fatalf("lost settings: %+v", got)
	}
	got.Config.Search.ExtraParams["test"] = []string{"value"}
	if len(mustView(t, restored).Config.Search.ExtraParams) != 0 {
		t.Fatal("view was not isolated")
	}
}

func TestEnableNotificationsRequiresAChat(t *testing.T) {
	m := testManager(t)
	v := mustView(t, m)
	if v.Telegram.Ready {
		t.Fatal("ready without a chat")
	}
	v.Config.Notifications.Enabled = true
	if _, err := m.Update(v.Config, v.Revision); !errors.Is(err, store.ErrNoTelegramChat) {
		t.Fatal("enabled notifications without a chat", err)
	}
	linkChat(t, m.Store, testAdmin(t, m.Store).ID, 456)
	execSQL(t, m.Store, `UPDATE telegram_chats SET blocked_at = now()`)
	if _, err := m.Update(v.Config, v.Revision); !errors.Is(err, store.ErrNoTelegramChat) {
		t.Fatal("enabled notifications with a chat that blocked the bot", err)
	}
	execSQL(t, m.Store, `UPDATE telegram_chats SET blocked_at = NULL`)
	v, err := m.Update(v.Config, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Config.Notifications.Enabled || !v.Telegram.Ready {
		t.Fatalf("failed to enable: %+v", v.Telegram)
	}
	// A fresh manager sees the same link.
	restored, err := NewManager(m.Store)
	if err != nil || !mustView(t, restored).Telegram.Ready {
		t.Fatal(err)
	}
	// With alerts on and the chat gone, the watch says why its alerts wait.
	execSQL(t, m.Store, `DELETE FROM telegram_chats`)
	if st := mustStatus(t, m); st.LastActionError != errNoTelegram {
		t.Fatalf("missing chat not shown: %+v", st)
	}
}

// fakeTelegramMe is a bot that answers getMe with status and body.
func fakeTelegramMe(t *testing.T, status int, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// Saving a token asks Telegram which bot it is, and only then saves anything.
func TestSaveTelegramAsksTelegramFirst(t *testing.T) {
	m := testManager(t)
	ctx := t.Context()
	admin := testAdmin(t, m.Store)
	saved := func() string {
		t.Helper()
		creds, err := m.Store.Credentials()
		if err != nil {
			t.Fatal(err)
		}
		return creds.Token
	}
	if _, err := m.SaveTelegram(ctx, "not a token", admin); err == nil {
		t.Fatal("saved a malformed token")
	}
	m.TelegramBase = fakeTelegramMe(t, 401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
	if _, err := m.SaveTelegram(ctx, "123:FAKE_SECRET", admin); err == nil || saved() != "" {
		t.Fatal("saved a token Telegram refused", err, saved())
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	m.TelegramBase = gone.URL
	if _, err := m.SaveTelegram(ctx, "123:FAKE_SECRET", admin); !errors.Is(err, ErrTelegramUnreachable) || saved() != "" {
		t.Fatal("saved a token while Telegram is unreachable", err, saved())
	}
	m.TelegramBase = fakeTelegramMe(t, 200, `{"ok":true,"result":{"id":99,"is_bot":true,"username":"TestBot"}}`)
	info, err := m.SaveTelegram(ctx, " 123:FAKE_SECRET ", admin)
	if err != nil || saved() != "123:FAKE_SECRET" {
		t.Fatal(err, saved())
	}
	if !info.TokenConfigured || info.TokenState != store.TokenSaved || info.Bot != "TestBot" || info.Ready {
		t.Fatalf("%+v", info)
	}
	// An empty token keeps the current one.
	if _, err = m.SaveTelegram(ctx, "", admin); err != nil || saved() != "123:FAKE_SECRET" {
		t.Fatal(err, saved())
	}
	// A token for another bot starts over: its links can't reach the old chats.
	linkChat(t, m.Store, admin.ID, 456)
	m.TelegramBase = fakeTelegramMe(t, 200, `{"ok":true,"result":{"id":100,"is_bot":true,"username":"OtherBot"}}`)
	info, err = m.SaveTelegram(ctx, "124:OTHER_SECRET", admin)
	if err != nil || info.Bot != "OtherBot" || info.Ready || info.LinkedChats != 0 {
		t.Fatalf("%+v %v", info, err)
	}
}

// "Check now" only asks the scrapers: it is refused while one is checking the
// watch, while the watch or every scraper waits, and once it is asked.
func TestManualCheckIsQueuedForTheScrapers(t *testing.T) {
	m := testManager(t)
	ctx := context.Background()
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('scraper-1', now())`)
	if err := m.RequestCheck(); err != nil {
		t.Fatal(err)
	}
	if st := mustStatus(t, m); !st.CheckRequested || st.Busy {
		t.Fatalf("check not queued: %+v", st)
	}
	if err := m.RequestCheck(); !errors.Is(err, store.ErrCheckQueued) {
		t.Fatal("second request accepted", err)
	}
	// Saving the settings cancels a check that has not started.
	v := mustView(t, m)
	if _, err := m.Update(v.Config, v.Revision); err != nil {
		t.Fatal(err)
	}
	if mustStatus(t, m).CheckRequested {
		t.Fatal("settings change kept the requested check")
	}
	execSQL(t, m.Store, `UPDATE watches SET locked_by = 'scraper-2', locked_until = $1`, time.Now().Add(time.Minute))
	if st := mustStatus(t, m); !st.Busy || m.RequestCheck() == nil {
		t.Fatal("check requested while a scraper is checking", st)
	}
	execSQL(t, m.Store, `UPDATE watches SET locked_by = NULL, locked_until = NULL, next_poll_at = $1`, time.Now().Add(time.Minute))
	if err := m.RequestCheck(); err == nil {
		t.Fatal("manual check ignored the watch's cooldown")
	}
	execSQL(t, m.Store, `UPDATE watches SET next_poll_at = 'epoch'`)
	execSQL(t, m.Store, `UPDATE scrapers SET blocked_reason = 'HTTP 403'`)
	if err := m.RequestCheck(); err == nil {
		t.Fatal("manual check bypassed the stop")
	}
	if err := m.Store.Resume(); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.RequestCheck(ctx); err != nil {
		t.Fatal(err)
	}
}

// The dashboard sees the scrapers that work together: searching stops only
// when every one of them is stopped, and the next search is the earliest free
// one. A scraper without a recent heartbeat does not count, and neither does
// one that stands by.
func TestStatusCombinesScrapers(t *testing.T) {
	m := testManager(t)
	now := time.Now().Truncate(time.Millisecond)
	// One product more than a scraper keeps on time, so two of them work.
	on := config.DefaultConfig()
	on.Search.Discovery, on.Monitor.Enabled = "manual", true
	for range store.WatchesPerScraper + 1 {
		if _, err := m.Store.CreateWatch(t.Context(), m.Store.Queries, on, testkit.Admin(t, m.Store.DB)); err != nil {
			t.Fatal(err)
		}
	}
	// A third one stands by: it could search at once, but it will not.
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('c', now())`)
	execSQL(t, m.Store, `INSERT INTO scrapers (id, next_request_at, last_heartbeat) VALUES ('a', $1, now()), ('b', $2, now())`, now.Add(time.Minute), now.Add(2*time.Minute))
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('gone', now() - interval '1 hour'), ('app', NULL)`)
	shared, err := m.Store.SharedStatus()
	if err != nil || shared.BlockedReason != "" || shared.NextRequestMS != now.Add(time.Minute).UnixMilli() {
		t.Fatal(shared, err)
	}
	execSQL(t, m.Store, `UPDATE scrapers SET blocked_reason = 'HTTP 403' WHERE id = 'a'`)
	st := mustStatus(t, m)
	if st.BlockedReason != "" || st.NextPollMS != now.Add(2*time.Minute).UnixMilli() {
		t.Fatalf("one stopped scraper stopped all: %+v", st)
	}
	execSQL(t, m.Store, `UPDATE scrapers SET blocked_reason = 'HTTP 429' WHERE id = 'b'`)
	if st := mustStatus(t, m); st.BlockedReason != "HTTP 403; HTTP 429" {
		t.Fatalf("all stopped but not shown: %+v", st)
	}
	if err := m.Store.Resume(); err != nil {
		t.Fatal(err)
	}
	if st := mustStatus(t, m); st.BlockedReason != "" {
		t.Fatal("resume did not clear every scraper", st)
	}
}

// With no scraper running, nothing would ever pick a check up: the dashboard
// says so and "check now" is refused.
func TestNoRunningScraperShowsAsStopped(t *testing.T) {
	m := testManager(t)
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('gone', now() - interval '10 minutes')`)
	if st := mustStatus(t, m); st.BlockedReason == "" {
		t.Fatalf("no running scraper not shown: %+v", st)
	}
	if err := m.RequestCheck(); err == nil {
		t.Fatal("check requested while no scraper runs")
	}
	execSQL(t, m.Store, `UPDATE scrapers SET last_heartbeat = now()`)
	if st := mustStatus(t, m); st.BlockedReason != "" {
		t.Fatalf("running scraper shown as stopped: %+v", st)
	}
}

func TestWatchState(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	due, later := now.UnixMilli(), now.UnixMilli()+60_000
	for _, tc := range []struct {
		name    string
		enabled bool
		st      store.Status
		want    WatchState
	}{
		{"off", false, store.Status{NextPollMS: due}, WatchPaused},
		{"off while the scrapers are blocked", false, store.Status{BlockedReason: "denied"}, WatchPaused},
		{"off with a check asked for", false, store.Status{CheckRequested: true}, WatchPaused},
		{"off during a check now", false, store.Status{Checking: true}, WatchChecking},
		{"on while the scrapers are blocked", true, store.Status{BlockedReason: "denied", NextPollMS: later}, WatchStopped},
		{"blocked wins over a check that still holds its lock", true, store.Status{BlockedReason: "denied", Checking: true}, WatchStopped},
		{"on and being checked", true, store.Status{Checking: true, NextPollMS: later}, WatchChecking},
		{"on and due", true, store.Status{NextPollMS: due}, WatchQueued},
		{"on with a check asked for", true, store.Status{CheckRequested: true, NextPollMS: later}, WatchQueued},
		{"on and not due yet", true, store.Status{NextPollMS: later}, WatchWaiting},
	} {
		if got := watchState(tc.enabled, tc.st, now); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// "Check now" on a product that is on and was never checked answers that a
// check is on its way: it is in the line already, and a swap followed by Check
// now would otherwise jump that line every time (#105). Once it was checked,
// or while it is paused, Check now works as before.
func TestCheckNowOnANewProductIsQueuedAlready(t *testing.T) {
	m := testManager(t)
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('scraper-1', now())`)
	execSQL(t, m.Store, `UPDATE watches SET enabled = true, next_poll_at = now() - interval '1 minute', last_success_at = NULL, last_error = ''`)
	if err := m.RequestCheck(); !errors.Is(err, store.ErrCheckQueued) {
		t.Fatalf("Check now on a new product: %v, want ErrCheckQueued", err)
	}
	if mustStatus(t, m).CheckRequested {
		t.Fatal("a check was requested anyway")
	}
	execSQL(t, m.Store, `UPDATE watches SET last_success_at = now() - interval '10 minutes'`)
	if err := m.RequestCheck(); err != nil {
		t.Fatalf("Check now on a product checked before: %v", err)
	}
}
