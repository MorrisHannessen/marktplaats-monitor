package store

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/secrets"
	"marktplaats-monitor/internal/testkit"
)

func scraperKeys(t testing.TB, fill byte) *secrets.Keys {
	t.Helper()
	keys, err := secrets.New(bytes.Repeat([]byte{fill}, 32), nil)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// scraperStore is s as a scraper opens it (#137): signed in as the scrapers'
// role, with only their key.
func scraperStore(t testing.TB, s *Store) *Store {
	t.Helper()
	st, err := OpenStore(context.Background(), testkit.AsRole(t, s.DB, testkit.ScraperRole), s.Mongo, "scraper-test", nil)
	if err != nil {
		t.Fatal(err)
	}
	st.ScraperKey = s.ScraperKey
	return st
}

// The scrapers' role holds exactly these privileges (#137). A scraper that needs
// more gets it from a migration, and this list changes with it on purpose; one
// that reaches a secret must never pass here.
func TestScraperPrivileges(t *testing.T) {
	s := testStore(t)
	rows, err := s.DB.Query(t.Context(), `
		SELECT c.relname || ':' || a.privilege_type
		FROM pg_class c, aclexplode(c.relacl) a
		WHERE a.grantee = 'monitor_scraper'::regrole
		UNION ALL
		SELECT c.relname || '.' || att.attname || ':' || a.privilege_type
		FROM pg_attribute att JOIN pg_class c ON c.oid = att.attrelid, aclexplode(att.attacl) a
		WHERE a.grantee = 'monitor_scraper'::regrole
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	var want []string
	add := func(privileges string, names ...string) {
		for _, name := range names {
			for _, p := range strings.Fields(privileges) {
				want = append(want, name+":"+p)
			}
		}
	}
	add("INSERT SELECT UPDATE", "ai_checks", "ai_usage", "photo_checks", "scrapers", "watch_deals", "watch_listings", "watch_searches")
	add("DELETE INSERT SELECT UPDATE", "listing_photos")
	add("SELECT", "alerts")
	add("INSERT", "alerts.watch_id", "alerts.item_id", "alerts.kind", "alerts.event_key", "alerts.search_key", "alerts.price_cents", "alerts.price_type", "alerts.created_at",
		"seller_messages.watch_id", "seller_messages.item_id", "seller_messages.title", "seller_messages.url", "seller_messages.body", "seller_messages.created_at", "seller_messages.expires_at", "seller_messages.watch_revision")
	add("UPDATE", "alerts.state", "alerts.finished_at")
	add("SELECT", "db_version", "deal_rules", "search_jobs", "skipped_sellers", "watches",
		"ai_credentials.api_key_scraper_sealed", "app_state.openai_model", "app_state.messaging_paused", "seller_messages.item_id", "users.id", "users.blocked_at", "users.deleted_at")
	add("SELECT UPDATE", "app_state.openai_paused_until", "app_state.openai_pause_reason", "app_state.openai_last_error")
	add("UPDATE", "search_jobs.status", "search_jobs.scraper_id", "search_jobs.started_at", "search_jobs.result", "search_jobs.error", "search_jobs.finished_at",
		"watches.locked_by", "watches.locked_until", "watches.check_requested_at", "watches.next_poll_at", "watches.last_error",
		"watches.last_success_at", "watches.last_fetched", "watches.last_new", "watches.last_queued")
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the scrapers' privileges changed:\n got %q\nwant %q", got, want)
	}
}

// What a hole in a scraper must not read (#93, #137).
func TestScraperCantReadSecrets(t *testing.T) {
	s := testStore(t)
	sc := scraperStore(t, s)
	for _, query := range []string{
		"SELECT * FROM marktplaats_sessions",
		"SELECT * FROM telegram_credentials",
		"SELECT * FROM marktplaats_account",
		"SELECT api_key_sealed FROM ai_credentials",
		"SELECT password_hash FROM users",
		"SELECT email FROM users",
		"SELECT * FROM sessions",
		"SELECT * FROM mcp_keys",
		"SELECT * FROM telegram_chats",
		"SELECT * FROM negotiations",
		"INSERT INTO watches (user_id, query) VALUES (gen_random_uuid(), 'x')",
		"DELETE FROM watch_listings",
	} {
		_, err := sc.DB.Exec(t.Context(), query)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "42501" {
			t.Errorf("%s: %v", query, err)
		}
	}
}

// The scrapers open their copy of the key with their own key, and the app keeps
// the copy in line with the key (#137).
func TestTheScrapersCopyOfTheAIKey(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.ScraperKey = scraperKeys(t, 's')
	sc := scraperStore(t, s)
	if _, err := sc.ScraperAIKey(t.Context()); !errors.Is(err, ai.ErrNoKey) {
		t.Fatalf("without a key: %v", err)
	}
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	if key, err := sc.ScraperAIKey(t.Context()); err != nil || key != fakeKey {
		t.Fatalf("the copy: %q %v", key, err)
	}
	if wrote, err := s.SyncScraperAIKey(t.Context()); err != nil || wrote {
		t.Fatalf("a copy in line was written again: %v %v", wrote, err)
	}

	// A key saved without the scrapers' key has no copy until the app writes
	// one. (After a rollback the copy is a stale one instead: below.)
	old := s.ForWatch("")
	old.ScraperKey = nil
	if err := old.SaveAIKey(t.Context(), fakeKey+"2", now); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.ScraperAIKey(t.Context()); !errors.Is(err, ai.ErrNoKey) {
		t.Fatalf("without a copy: %v", err)
	}
	if wrote, err := s.SyncScraperAIKey(t.Context()); err != nil || !wrote {
		t.Fatalf("no copy written: %v %v", wrote, err)
	}
	if key, err := sc.ScraperAIKey(t.Context()); err != nil || key != fakeKey+"2" {
		t.Fatalf("the new copy: %q %v", key, err)
	}

	// A stale copy: the old key's, sealed with the scrapers' key.
	stale, err := s.ScraperKey.Seal(PlaceAIKeyScraper, []byte(fakeKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Queries.SetAIKeyScraperSealed(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if wrote, err := s.SyncScraperAIKey(t.Context()); err != nil || !wrote {
		t.Fatalf("a stale copy stayed: %v %v", wrote, err)
	}

	// A new scraper key: the old copy doesn't open, the app writes it again.
	s.ScraperKey = scraperKeys(t, 'n')
	sc.ScraperKey = s.ScraperKey
	if _, err := sc.ScraperAIKey(t.Context()); !errors.Is(err, ai.ErrKeyUnreadable) {
		t.Fatalf("a copy for another key: %v", err)
	}
	if wrote, err := s.SyncScraperAIKey(t.Context()); err != nil || !wrote {
		t.Fatalf("not written for the new key: %v %v", wrote, err)
	}
	if key, err := sc.ScraperAIKey(t.Context()); err != nil || key != fakeKey+"2" {
		t.Fatalf("after a new scraper key: %q %v", key, err)
	}
}

// The AI check runs as the scrapers' role: the key from their copy, the budget,
// and a pause after a refused key.
func TestTheScrapersJudgeRunsAsItsRole(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.ScraperKey = scraperKeys(t, 's')
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	f := newFakeOpenAI(t)
	judge := scam.NewAPIJudge(ScraperJudgeStore{scraperStore(t, s)}, ai.Config{BaseURL: f.URL + "/v1", Prices: testPrices, ScamBudget: 1_000_000}, "")
	judge.Client.RetryWait = 10 * time.Millisecond
	judge.Now = func() time.Time { return now }
	if !judge.Usable(t.Context()) {
		t.Fatal("not usable as the scrapers' role")
	}
	if _, err := judge.JudgeScam(t.Context(), testCase(t)); err != nil || f.auths[0] != "Bearer "+fakeKey {
		t.Fatal(err, f.auths)
	}
	if u := usageOn(t, s, now); u.Calls != 1 || u.Reserved != 0 {
		t.Fatalf("%+v", u)
	}
	f.reply = openAIError(401, "invalid_api_key", "invalid_request_error", "Incorrect API key provided.")
	if _, err := judge.JudgeScam(t.Context(), testCase(t)); err == nil {
		t.Fatal("a refused key passed")
	}
	if until, _, err := judge.Paused(t.Context()); err != nil || until.IsZero() {
		t.Fatalf("no pause after a refused key: %v %v", until, err)
	}
}

// A watch that drafts a message for each new listing does so as the scrapers'
// role too, and not while drafting is paused.
func TestTheScrapersRoleWritesDrafts(t *testing.T) {
	s, now := testStore(t), time.Now()
	cfg := manualTestConfig()
	cfg.Messaging = config.DefaultMessaging()
	cfg.Messaging.Mode = "drafts"
	cfg.Monitor.NotifyExisting = true
	sc := scraperStore(t, s).ForWatch(newWatch(t, s, cfg).WatchID)
	mustRecord(t, sc, []marktplaats.Product{sample("m1", 20000)}, cfg, now)
	mustRecord(t, sc, []marktplaats.Product{sample("m1", 20000), sample("m2", 20000)}, cfg, now.Add(time.Second))
	if items, err := s.SellerMessages(t.Context(), "", ""); err != nil || len(items) != 1 || items[0].ItemID != "m2" {
		t.Fatalf("drafts: %v %v", items, err)
	}
	if err := s.Queries.SetMessagingPaused(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	mustRecord(t, sc, []marktplaats.Product{sample("m2", 20000), sample("m3", 20000)}, cfg, now.Add(2*time.Second))
	if items, _ := s.SellerMessages(t.Context(), "", ""); len(items) != 1 {
		t.Fatalf("a draft while paused: %v", items)
	}
}

// A pending alert whose listing is gone is cancelled by the scraper that finds
// it, as its role.
func TestTheScrapersRoleCancelsAnAlertWithoutItsListing(t *testing.T) {
	s, now := testStore(t), time.Now()
	cfg := manualTestConfig()
	cfg.Notifications.Enabled = true
	sc := scraperStore(t, s).ForWatch(newWatch(t, s, cfg).WatchID)
	mustRecord(t, sc, nil, cfg, now)
	mustRecord(t, sc, []marktplaats.Product{sample("m1", 20000)}, cfg, now.Add(time.Second))
	if alerts, err := sc.Pending(); err != nil || len(alerts) != 1 {
		t.Fatalf("pending: %v %v", alerts, err)
	}
	if n, err := s.Mongo.DeleteListingsSeenBefore(t.Context(), []string{"m1"}, now.Add(time.Hour)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if alerts, err := sc.Pending(); err != nil || len(alerts) != 0 {
		t.Fatalf("after the listing went: %v %v", alerts, err)
	}
	var state string
	if err := s.DB.QueryRow(t.Context(), "SELECT state FROM alerts WHERE item_id = 'm1'").Scan(&state); err != nil || state != "cancelled" {
		t.Fatalf("state %q %v", state, err)
	}
	if _, err := sc.DB.Exec(t.Context(), "INSERT INTO alerts (watch_id, item_id, kind, event_key, search_key, price_type, state) SELECT watch_id, item_id, 'new', 'new:m1:x', search_key, price_type, 'sent' FROM alerts"); !isDenied(err) {
		t.Fatalf("added a sent alert: %v", err)
	}
}

// The scrapers' role sees and spends only the scam check's budget, not the
// buyer's (#137).
func TestTheScrapersRoleSpendsOnlyOnTheScamCheck(t *testing.T) {
	s, now := testStore(t), time.Now()
	sc := scraperStore(t, s)
	for _, purpose := range []string{ai.PurposeScam, ai.PurposeBuyer} {
		if ok, err := s.ReserveAI(t.Context(), purpose, ai.Day(now), 5, 1_000_000); err != nil || !ok {
			t.Fatal(purpose, ok, err)
		}
	}
	if ok, err := sc.ReserveAI(t.Context(), ai.PurposeScam, ai.Day(now), 5, 1_000_000); err != nil || !ok {
		t.Fatal("scam", ok, err)
	}
	if u, err := sc.AIUsage(t.Context(), ai.PurposeBuyer, ai.Day(now), ai.Day(now)); err != nil || u.Reserved != 0 {
		t.Fatalf("the buyer's usage showed: %+v %v", u, err)
	}
	tag, err := sc.DB.Exec(t.Context(), "UPDATE ai_usage SET reserved_micro_usd = 0")
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("updated %v rows: %v", tag.RowsAffected(), err)
	}
	if _, err := sc.DB.Exec(t.Context(), "INSERT INTO ai_usage (purpose, day) VALUES ('buyer', CURRENT_DATE + 1)"); err == nil {
		t.Fatal("added a buyer row")
	}
	if u, err := s.AIUsage(t.Context(), ai.PurposeBuyer, ai.Day(now), ai.Day(now)); err != nil || u.Reserved != 5 {
		t.Fatalf("the buyer's usage changed: %+v %v", u, err)
	}
}

// A scraper reads only its copy (#137), even next to the app key: a copy a
// rolled-back build left with an old key is what it uses, until the app's
// start writes the copy again. Without its own key it has none.
func TestAScraperReadsOnlyItsCopy(t *testing.T) {
	s, now := testStore(t), time.Now()
	s.ScraperKey = scraperKeys(t, 's')
	if err := s.SaveAIKey(t.Context(), fakeKey, now); err != nil {
		t.Fatal(err)
	}
	stale, err := s.ScraperKey.Seal(PlaceAIKeyScraper, []byte("sk-old"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Queries.SetAIKeyScraperSealed(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if key, err := s.ScraperAIKey(t.Context()); err != nil || key != "sk-old" {
		t.Fatalf("with a stale copy: %q %v", key, err)
	}
	if _, err := s.SyncScraperAIKey(t.Context()); err != nil {
		t.Fatal(err)
	}
	if key, err := s.ScraperAIKey(t.Context()); err != nil || key != fakeKey {
		t.Fatalf("after the app's start: %q %v", key, err)
	}
	s.ScraperKey = nil
	if _, err := s.ScraperAIKey(t.Context()); !errors.Is(err, ai.ErrNoKey) {
		t.Fatalf("without the scrapers' key: %v", err)
	}
}

func isDenied(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "42501"
}
