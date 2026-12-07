//go:build integration

package db

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SQLSTATEs of the constraint violations below.
const (
	codeCheck      = "23514"
	codeForeignKey = "23503"
	codeUnique     = "23505"
	codeNotNull    = "23502"
)

// appTables are the tables of the migrations.
var appTables = []string{
	"ai_checks", "ai_credentials", "ai_usage", "alerts", "app_state", "approvals", "buyer_accounts", "buyer_actions", "buyer_notices", "buyer_switches", "chatgpt_auth", "chatgpt_login", "code_limits", "deal_rules", "email_tokens", "emails", "listing_photos", "login_attempts", "mail_budget",
	"marktplaats_account", "marktplaats_sessions", "mcp_calls", "mcp_keys", "negotiation_events", "negotiations", "oauth_clients", "oauth_codes", "oauth_grants", "oauth_states", "oauth_tokens", "password_resets", "pending_signups", "photo_checks", "reauth_codes", "scrapers", "search_jobs", "seller_messages",
	"sessions", "skipped_sellers", "telegram_buyer_messages", "telegram_chats", "telegram_credentials", "telegram_link_codes", "telegram_pending_answers", "users", "watch_deals",
	"watch_listings", "watch_searches", "watches",
}

const searchKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var testTime = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

func migratedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := openPool(t, newTestDatabase(t))
	if err := Migrate(t.Context(), pool, quiet); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	return pool
}

type row map[string]any

// with returns a copy of r with the given columns changed; a nil value
// becomes NULL.
func (r row) with(pairs ...any) row {
	out := maps.Clone(r)
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i].(string)] = pairs[i+1]
	}
	return out
}

// without returns a copy of r without the given columns, so they get their
// default.
func (r row) without(columns ...string) row {
	out := maps.Clone(r)
	for _, column := range columns {
		delete(out, column)
	}
	return out
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// insert adds r to table and returns the new row's id, or "" for tables
// without an id column.
func insert(ctx context.Context, db querier, table string, r row) (string, error) {
	columns := slices.Sorted(maps.Keys(r))
	placeholders := make([]string, len(columns))
	values := make([]any, len(columns))
	for i, column := range columns {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
		values[i] = r[column]
	}
	returning := "''"
	if table == "users" || table == "watches" || table == "alerts" || table == "seller_messages" || table == "oauth_grants" || table == "negotiations" || table == "approvals" {
		returning = "id::text"
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING %s",
		table, strings.Join(columns, ", "), strings.Join(placeholders, ", "), returning)
	if len(columns) == 0 {
		query = fmt.Sprintf("INSERT INTO %s DEFAULT VALUES RETURNING %s", table, returning)
	}
	var id string
	err := db.QueryRow(ctx, query, values...).Scan(&id)
	return id, err
}

func mustInsert(t *testing.T, db querier, table string, r row) string {
	t.Helper()
	id, err := insert(t.Context(), db, table, r)
	if err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}
	return id
}

func validUser(email string) row {
	return row{"email": email, "salt": make([]byte, 16), "password_hash": make([]byte, 32)}
}

// validWatch is DefaultConfig() as a row.
func validWatch(userID any) row {
	return row{
		"user_id": userID, "discovery": "deals", "query": "ps5", "include_reserved": true,
		"parent_category_id": nil, "category_id": nil, "postcode": "", "distance_m": nil,
		"min_price_cents": nil, "max_price_cents": nil, "sort_by": "SORT_INDEX", "sort_order": "DECREASING",
		"page_limit": 50, "page_offset": 0, "attribute_ids": []int32{}, "attribute_keys": []string{},
		"attribute_ranges": []string{}, "offered_since": nil, "extra_params": map[string][]string{},
		"enabled": false, "interval_seconds": 300, "notify_existing": false, "seller_checks": true,
		"alerts_enabled": false, "alert_min_cents": nil, "alert_max_cents": nil,
		"allowed_price_types": []string{"FIXED"}, "include_keywords": []string{}, "exclude_keywords": []string{},
		"exclude_reserved": true, "exclude_promoted": false, "notify_price_drop": false,
		"min_price_drop_cents": 500, "max_alert_age_minutes": 60,
		"message_mode": "off", "message_template": "Hallo, is {title} nog beschikbaar?", "message_max_age_minutes": 60,
	}
}

func validListing(watchID, itemID string) row {
	return row{"watch_id": watchID, "item_id": itemID, "first_seen_at": testTime, "last_seen_at": testTime,
		"price_cents": int64(25000), "price_type": "FIXED", "distance_m": nil, "alert_anchor_cents": int64(25000)}
}

func validDeal(watchID, itemID string) row {
	return row{"watch_id": watchID, "search_key": searchKey, "item_id": itemID, "first_seen_at": testTime,
		"last_seen_at": testTime, "best_price_cents": int64(25000), "saved_at": nil, "saved_reason": ""}
}

func validAlert(watchID, itemID string) row {
	return row{"watch_id": watchID, "item_id": itemID, "kind": "new", "event_key": "new:" + itemID,
		"search_key": searchKey, "price_cents": int64(25000), "price_type": "FIXED", "created_at": testTime}
}

func validMessage(watchID, itemID string) row {
	return row{"watch_id": watchID, "item_id": itemID, "title": "PS5", "url": "https://www.marktplaats.nl/v/" + itemID,
		"body": "Hallo", "created_at": testTime, "expires_at": testTime.Add(time.Hour), "watch_revision": int64(1)}
}

func validAICheck(itemID string) row {
	return row{"item_id": itemID, "percent": 40, "verdict": "suspicious", "summary": "s", "reasons": []string{"r"},
		"odd_details": []string{}, "ai_written": false, "price_cents": int64(25000), "complete": true,
		"model": "m", "checked_at": testTime}
}

func validNegotiation(userID, watchID, itemID string) row {
	return row{"user_id": userID, "watch_id": watchID, "item_id": itemID, "title": "PS5", "url": "https://www.marktplaats.nl/v/" + itemID,
		"price_type": "FIXED", "rules": map[string]any{"version": 1, "mode": "off"}}
}

func validApproval(negotiationID string) row {
	return row{"negotiation_id": negotiationID, "kind": "price", "step": map[string]any{"send": []any{}}, "seen_seq": 0,
		"created_at": testTime, "expires_at": testTime.Add(time.Hour)}
}

func validEvent(negotiationID string, seq int) row {
	return row{"negotiation_id": negotiationID, "seq": seq, "kind": "message_in", "actor": "seller", "body": "Hoi"}
}

// validAction is an action of a negotiation; a key "k<n>" takes queue place n.
func validAction(negotiationID, userID, key string) row {
	seq := 1
	if len(key) == 2 && key[0] == 'k' && key[1] >= '1' && key[1] <= '9' {
		seq = int(key[1] - '0')
	}
	return row{"negotiation_id": negotiationID, "user_id": userID, "send_key": key, "step_id": "0192f3a4-0000-7000-8000-0000000000aa",
		"position": 0, "seq": seq, "kind": "message", "body": "Hoi", "made_by": "ai"}
}

// TestSchemaAcceptsValidRows inserts one valid row into every table, with the
// optional columns left to their defaults, and reads the defaults back.
func TestSchemaAcceptsValidRows(t *testing.T) {
	t.Parallel()
	pool := migratedPool(t)
	ctx := t.Context()
	user := mustInsert(t, pool, "users", validUser("someone@example.com"))
	mustInsert(t, pool, "sessions", row{"token_hash": make([]byte, 32), "user_id": user, "expires_at": testTime})
	mustInsert(t, pool, "mcp_keys", row{"user_id": user, "token_hash": make([]byte, 32), "hint": "abcd", "created_at": testTime})
	mustInsert(t, pool, "mcp_calls", row{"user_id": user, "calls": 1, "since": testTime})
	mustInsert(t, pool, "oauth_clients", row{"client_id": "mmc_a", "kind": "registered", "name": "Claude", "redirect_uris": []string{"https://claude.ai/cb"}, "created_at": testTime})
	grant := mustInsert(t, pool, "oauth_grants", row{"user_id": user, "client_id": "mmc_a", "redirect_host": "claude.ai", "scope": "account", "resource": "https://example.com/mcp", "created_at": testTime})
	mustInsert(t, pool, "oauth_codes", row{"code_hash": make([]byte, 32), "grant_id": grant, "redirect_uri": "https://claude.ai/cb", "code_challenge": "c", "expires_at": testTime})
	mustInsert(t, pool, "oauth_tokens", row{"token_hash": make([]byte, 32), "grant_id": grant, "kind": "access", "expires_at": testTime})
	watch := mustInsert(t, pool, "watches", validWatch(user))
	owners := mustInsert(t, pool, "watches", validWatch(nil).with("discovery", "manual", "postcode", "1011AB",
		"distance_m", 5000, "parent_category_id", 356, "category_id", 2954, "min_price_cents", int64(100),
		"max_price_cents", int64(100), "alert_min_cents", int64(0), "alert_max_cents", int64(0),
		"allowed_price_types", []string{"MIN_BID", "FIXED"}, "offered_since", testTime,
		"extra_params", map[string][]string{"a": {"1", "2"}}, "message_mode", "drafts", "sort_by", "LOCATION"))
	// With drafts off, the app keeps whatever expiry was typed, as Validate does.
	mustInsert(t, pool, "watches", validWatch(nil).with("message_mode", "off", "message_max_age_minutes", 0))
	mustInsert(t, pool, "watch_listings", validListing(watch, "m1"))
	mustInsert(t, pool, "watch_listings", validListing(owners, "m1").with("price_cents", nil, "price_type", "SEE_DESCRIPTION", "distance_m", 1200, "alert_anchor_cents", nil))
	mustInsert(t, pool, "watch_deals", validDeal(watch, "m1").with("saved_at", testTime, "saved_reason", "At or below your alert price when saved"))
	mustInsert(t, pool, "watch_deals", validDeal(owners, "m1").with("best_price_cents", nil).without("saved_reason"))
	mustInsert(t, pool, "watch_searches", row{"watch_id": watch, "search_key": searchKey, "baseline_at": testTime})
	mustInsert(t, pool, "alerts", validAlert(watch, "m1"))
	mustInsert(t, pool, "alerts", validAlert(watch, "m1").with("kind", "drop", "event_key", "drop:m1:20000",
		"state", "sent", "finished_at", testTime))
	mustInsert(t, pool, "seller_messages", validMessage(watch, "m1"))
	mustInsert(t, pool, "listing_photos", row{"item_id": "m1", "dhash": int64(-1), "seller_id": nil, "seen_at": testTime})
	mustInsert(t, pool, "photo_checks", row{"item_id": "m1", "photos_checked": 3, "matched_item_ids": []string{"m2"}, "checked_at": testTime})
	mustInsert(t, pool, "ai_checks", validAICheck("m1"))
	mustInsert(t, pool, "scrapers", row{"id": "local"})
	mustInsert(t, pool, "telegram_credentials", row{"bot_token_sealed": []byte{1}, "chat_id": "42"})
	mustInsert(t, pool, "chatgpt_auth", row{"tokens_sealed": []byte{1}, "account_id": "acc", "expires_at": testTime})
	mustInsert(t, pool, "ai_credentials", row{"api_key_sealed": []byte{1}, "key_hint": "abcd", "saved_at": testTime})
	mustInsert(t, pool, "ai_usage", row{"purpose": "scam", "day": testTime, "calls": 3, "cost_micro_usd": 1500, "reserved_micro_usd": 3000})
	mustInsert(t, pool, "marktplaats_account", row{"account_id": "12345", "name": "n", "secret": []byte{1}, "expires_at": testTime})
	mustInsert(t, pool, "buyer_accounts", row{"user_id": user, "settings": map[string]any{"version": 1}})
	negotiation := mustInsert(t, pool, "negotiations", validNegotiation(user, watch, "m1"))
	mustInsert(t, pool, "negotiations", validNegotiation(user, watch, "m2").with("state", "waiting_for_you", "resume_state", "agreed", "agreed_cents", int64(25000),
		"seller_id", int64(7), "asking_cents", int64(30000), "driver", "user", "paused_at", testTime, "dry_run", true,
		"claim_id", "0192f3a4-0000-7000-8000-0000000000bb", "locked_by", "agent", "locked_until", testTime))
	// A finished one, and a new one on the same listing.
	mustInsert(t, pool, "negotiations", validNegotiation(user, watch, "m1").with("state", "lost", "finished_at", testTime, "texts_cleared_at", testTime, "texts_cleared_seq", int64(0), "idle_noticed_at", testTime))
	approval := mustInsert(t, pool, "approvals", validApproval(negotiation))
	mustInsert(t, pool, "approvals", validApproval(negotiation).with("status", "answered", "closed_at", testTime, "answer", "write",
		"answer_text", "Ik bied 265", "answered_by", user, "answered_via", "telegram", "answered_from", "42", "spends_money", true))
	mustInsert(t, pool, "negotiation_events", validEvent(negotiation, 1).with("external_id", "x1"))
	mustInsert(t, pool, "negotiation_events", validEvent(negotiation, 2).with("kind", "state", "actor", "app", "state_from", "found", "state_to", "contacted", "body", "",
		"approval_id", approval, "data", map[string]any{"answer": "yes"}))
	mustInsert(t, pool, "buyer_actions", validAction(negotiation, user, "k1"))
	mustInsert(t, pool, "buyer_actions", validAction(negotiation, user, "k2").with("kind", "bid", "body", "", "amount_cents", int64(25000), "status", "sending",
		"claim_id", "0192f3a4-0000-7000-8000-0000000000cc", "locked_by", "sender", "locked_until", testTime))
	mustInsert(t, pool, "buyer_actions", validAction(negotiation, user, "k3").with("status", "dry_run", "finished_at", testTime, "made_by", "user"))
	// The buyer's switches and notices (#83).
	mustInsert(t, pool, "buyer_switches", row{"user_id": user, "enabled_at": testTime, "enabled_by": user, "stopped_at": testTime, "stopped_via": "telegram", "updated_at": testTime})
	mustInsert(t, pool, "buyer_notices", row{"user_id": user, "kind": "cap_hit", "data": map[string]any{"cap": "bids"}, "created_at": testTime})
	if _, err := pool.Exec(ctx, "UPDATE negotiations SET paused_at = $2, pause_reason = 'stop' WHERE id = $1", negotiation, testTime); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE watches SET buyer_paused_at = $2 WHERE id = $1", watch, testTime); err != nil {
		t.Fatal(err)
	}
	var negotiationState, driver string
	var seq int64
	var wake *time.Time
	if err := pool.QueryRow(ctx, "SELECT state, driver, event_seq, wake_at FROM negotiations WHERE id = $1", negotiation).Scan(&negotiationState, &driver, &seq, &wake); err != nil || negotiationState != "found" || driver != "ai" || seq != 0 || wake != nil {
		t.Errorf("new negotiation: %s %s %d %v %v; want found, ai, 0, no wake-up", negotiationState, driver, seq, wake, err)
	}

	var revision int64
	var nextPoll time.Time
	var lastError string
	if err := pool.QueryRow(ctx, "SELECT revision, next_poll_at, last_error FROM watches WHERE id = $1", watch).Scan(&revision, &nextPoll, &lastError); err != nil {
		t.Fatal(err)
	}
	if revision != 1 || lastError != "" || time.Since(nextPoll) > time.Minute {
		t.Errorf("new watch: revision %d, next_poll_at %v, last_error %q; want 1, about now, empty", revision, nextPoll, lastError)
	}
	var buyRules string
	var buyRevision, accountRevision int64
	if err := pool.QueryRow(ctx, "SELECT buy_rules::text, buy_rules_revision FROM watches WHERE id = $1", watch).Scan(&buyRules, &buyRevision); err != nil || buyRules != `{"mode": "off", "version": 1}` || buyRevision != 1 {
		t.Errorf("new watch: buy rules %s, revision %d, %v; want off and 1", buyRules, buyRevision, err)
	}
	if err := pool.QueryRow(ctx, "SELECT revision FROM buyer_accounts WHERE user_id = $1", user).Scan(&accountRevision); err != nil || accountRevision != 1 {
		t.Errorf("buyer account: revision %d, %v; want 1", accountRevision, err)
	}
	var turn int
	if err := pool.QueryRow(ctx, "SELECT discovery_turn FROM watch_searches WHERE watch_id = $1", watch).Scan(&turn); err != nil || turn != 0 {
		t.Errorf("discovery_turn = %d, %v; want 0", turn, err)
	}
	var state string
	var finished *time.Time
	if err := pool.QueryRow(ctx, "SELECT state, finished_at FROM alerts WHERE event_key = 'new:m1'").Scan(&state, &finished); err != nil || state != "pending" || finished != nil {
		t.Errorf("new alert: state %q, finished_at %v, %v; want pending and NULL", state, finished, err)
	}
	var paused bool
	var retry *time.Time
	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*), bool_or(messaging_paused), max(telegram_retry_at) FROM app_state").Scan(&rows, &paused, &retry); err != nil || rows != 1 || paused || retry != nil {
		t.Errorf("app_state: %d rows, paused %v, retry %v, %v; want the one row the migration adds, not paused", rows, paused, retry, err)
	}
	var blocked string
	var failures int
	if err := pool.QueryRow(ctx, "SELECT blocked_reason, failures FROM scrapers WHERE id = 'local'").Scan(&blocked, &failures); err != nil || blocked != "" || failures != 0 {
		t.Errorf("new scraper: blocked %q, failures %d, %v; want empty and 0", blocked, failures, err)
	}
}

// TestSchemaRejects checks that each constraint refuses what it is there for.
// Every case first inserts the rows it builds on, so the failing insert is the
// only reason for the error.
func TestSchemaRejects(t *testing.T) {
	t.Parallel()
	pool := migratedPool(t)
	type fixture struct{ user, watch, negotiation string }
	cases := []struct {
		name  string
		table string
		row   func(f fixture) row
		code  string
	}{
		{"email that differs only in case", "users", func(fixture) row { return validUser("Taken@Example.com") }, codeUnique},
		{"unknown role", "users", func(fixture) row { return validUser("role@example.com").with("role", "owner") }, codeCheck},
		{"short token hash", "sessions", func(f fixture) row {
			return row{"token_hash": make([]byte, 31), "user_id": f.user, "expires_at": testTime}
		}, codeCheck},
		{"short agent key hash", "mcp_keys", func(f fixture) row {
			return row{"user_id": f.user, "token_hash": make([]byte, 31), "hint": "abcd", "created_at": testTime}
		}, codeCheck},
		{"agent key without its hint", "mcp_keys", func(f fixture) row {
			return row{"user_id": f.user, "token_hash": make([]byte, 32), "hint": "", "created_at": testTime}
		}, codeCheck},
		{"negative agent calls", "mcp_calls", func(f fixture) row {
			return row{"user_id": f.user, "calls": -1, "since": testTime}
		}, codeCheck},
		{"OAuth client of an unknown kind", "oauth_clients", func(fixture) row {
			return row{"client_id": "mmc_k", "kind": "other", "name": "x", "redirect_uris": []string{"https://a.example/cb"}, "created_at": testTime}
		}, codeCheck},
		{"OAuth client without a redirect URI", "oauth_clients", func(fixture) row {
			return row{"client_id": "mmc_r", "kind": "registered", "name": "x", "redirect_uris": []string{}, "created_at": testTime}
		}, codeCheck},
		{"OAuth grant of an unknown client", "oauth_grants", func(f fixture) row {
			return row{"user_id": f.user, "client_id": "mmc_nobody", "redirect_host": "a", "scope": "account", "resource": "r", "created_at": testTime}
		}, codeForeignKey},
		{"session of an unknown user", "sessions", func(fixture) row {
			return row{"token_hash": make([]byte, 32), "user_id": "0192f3a4-0000-7000-8000-000000000000", "expires_at": testTime}
		}, codeForeignKey},
		{"watch of an unknown user", "watches", func(fixture) row { return validWatch("0192f3a4-0000-7000-8000-000000000000") }, codeForeignKey},
		{"empty discovery", "watches", func(f fixture) row { return validWatch(f.user).with("discovery", "") }, codeCheck},
		{"blank query", "watches", func(f fixture) row { return validWatch(f.user).with("query", "  ") }, codeCheck},
		{"category without parent", "watches", func(f fixture) row { return validWatch(f.user).with("category_id", 2954) }, codeCheck},
		{"distance without postcode", "watches", func(f fixture) row { return validWatch(f.user).with("distance_m", 5000) }, codeCheck},
		{"minimum price above maximum", "watches", func(f fixture) row {
			return validWatch(f.user).with("min_price_cents", int64(200), "max_price_cents", int64(100))
		}, codeCheck},
		{"alert minimum above maximum", "watches", func(f fixture) row {
			return validWatch(f.user).with("alert_min_cents", int64(200), "alert_max_cents", int64(100))
		}, codeCheck},
		{"negative price", "watches", func(f fixture) row { return validWatch(f.user).with("max_price_cents", int64(-1)) }, codeCheck},
		{"no allowed price types", "watches", func(f fixture) row { return validWatch(f.user).with("allowed_price_types", []string{}) }, codeCheck},
		{"unknown price type", "watches", func(f fixture) row {
			return validWatch(f.user).with("allowed_price_types", []string{"FIXED", "SEE_DESCRIPTION"})
		}, codeCheck},
		{"unknown sort", "watches", func(f fixture) row { return validWatch(f.user).with("sort_by", "DATE") }, codeCheck},
		{"interval under a minute", "watches", func(f fixture) row { return validWatch(f.user).with("interval_seconds", 59) }, codeCheck},
		{"page limit 0", "watches", func(f fixture) row { return validWatch(f.user).with("page_limit", 0) }, codeCheck},
		{"drafts that never expire", "watches", func(f fixture) row {
			return validWatch(f.user).with("message_mode", "drafts", "message_max_age_minutes", 0)
		}, codeCheck},
		{"automatic messages", "watches", func(f fixture) row { return validWatch(f.user).with("message_mode", "automatic") }, codeCheck},
		{"extra params not an object", "watches", func(f fixture) row { return validWatch(f.user).with("extra_params", []string{}) }, codeCheck},
		{"buy rules not an object", "watches", func(f fixture) row { return validWatch(f.user).with("buy_rules", []string{}) }, codeCheck},
		{"buy rules revision 0", "watches", func(f fixture) row { return validWatch(f.user).with("buy_rules_revision", 0) }, codeCheck},
		{"buyer account not an object", "buyer_accounts", func(f fixture) row { return row{"user_id": f.user, "settings": []int{1}} }, codeCheck},
		{"buyer account of an unknown user", "buyer_accounts", func(fixture) row {
			return row{"user_id": "0192f3a4-0000-7000-8000-000000000000", "settings": map[string]any{}}
		}, codeForeignKey},
		{"buyer account revision 0", "buyer_accounts", func(f fixture) row {
			return row{"user_id": f.user, "settings": map[string]any{}, "revision": 0}
		}, codeCheck},
		{"missing setting", "watches", func(f fixture) row { return validWatch(f.user).without("seller_checks") }, codeNotNull},
		{"listing of an unknown watch", "watch_listings", func(fixture) row {
			return validListing("0192f3a4-0000-7000-8000-000000000000", "m2")
		}, codeForeignKey},
		{"deal without a watch listing", "watch_deals", func(f fixture) row { return validDeal(f.watch, "m2") }, codeForeignKey},
		{"search key that is not a SHA-256", "watch_deals", func(f fixture) row { return validDeal(f.watch, "m1").with("search_key", "abc") }, codeCheck},
		{"saved without a reason", "watch_deals", func(f fixture) row { return validDeal(f.watch, "m1").with("saved_at", testTime) }, codeCheck},
		{"reason without saved", "watch_deals", func(f fixture) row { return validDeal(f.watch, "m1").with("saved_reason", "x") }, codeCheck},
		{"best price 0", "watch_deals", func(f fixture) row { return validDeal(f.watch, "m1").with("best_price_cents", int64(0)) }, codeCheck},
		{"discovery turn 6", "watch_searches", func(f fixture) row {
			return row{"watch_id": f.watch, "search_key": searchKey, "baseline_at": testTime, "discovery_turn": 6}
		}, codeCheck},
		{"alert without a watch listing", "alerts", func(f fixture) row { return validAlert(f.watch, "m2") }, codeForeignKey},
		{"same alert twice", "alerts", func(f fixture) row { return validAlert(f.watch, "m1") }, codeUnique},
		{"unknown alert kind", "alerts", func(f fixture) row {
			return validAlert(f.watch, "m1").with("kind", "gone", "event_key", "gone:m1")
		}, codeCheck},
		{"event key of another kind", "alerts", func(f fixture) row {
			return validAlert(f.watch, "m1").with("kind", "drop", "event_key", "target:m1:100")
		}, codeCheck},
		{"event key of a listing whose ID starts the same", "alerts", func(f fixture) row {
			return validAlert(f.watch, "m1").with("event_key", "new:m12")
		}, codeCheck},
		{"sent without finished_at", "alerts", func(f fixture) row {
			return validAlert(f.watch, "m1").with("event_key", "drop:m1:1", "kind", "drop", "state", "sent")
		}, codeCheck},
		{"pending with finished_at", "alerts", func(f fixture) row {
			return validAlert(f.watch, "m1").with("event_key", "drop:m1:2", "kind", "drop", "finished_at", testTime)
		}, codeCheck},
		{"second draft for a listing", "seller_messages", func(f fixture) row { return validMessage(f.watch, "m1") }, codeUnique},
		{"sent message", "seller_messages", func(f fixture) row { return validMessage(f.watch, "m2").with("state", "sent") }, codeCheck},
		{"draft that expires when made", "seller_messages", func(f fixture) row {
			return validMessage(f.watch, "m2").with("expires_at", testTime)
		}, codeCheck},
		{"negative photos checked", "photo_checks", func(fixture) row {
			return row{"item_id": "m2", "photos_checked": -1, "matched_item_ids": []string{}, "checked_at": testTime}
		}, codeCheck},
		{"scam percent over 100", "ai_checks", func(fixture) row { return validAICheck("m2").with("percent", 101) }, codeCheck},
		{"unknown verdict", "ai_checks", func(fixture) row { return validAICheck("m2").with("verdict", "maybe") }, codeCheck},
		{"scraper without an ID", "scrapers", func(fixture) row { return row{"id": ""} }, codeCheck},
		{"lease without an end", "scrapers", func(fixture) row { return row{"id": "b", "lease_owner": "x"} }, codeCheck},
		{"second Telegram bot", "telegram_credentials", func(fixture) row {
			return row{"id": false, "bot_token_sealed": []byte{1}, "chat_id": "c"}
		}, codeCheck},
		{"second ChatGPT sign-in", "chatgpt_auth", func(fixture) row {
			return row{"id": false, "tokens_sealed": []byte{1}, "account_id": "a", "expires_at": testTime}
		}, codeCheck},
		{"second AI key", "ai_credentials", func(fixture) row {
			return row{"id": false, "api_key_sealed": []byte{1}, "key_hint": "abcd", "saved_at": testTime}
		}, codeCheck},
		{"AI key without a sealed value", "ai_credentials", func(fixture) row {
			return row{"api_key_sealed": nil, "key_hint": "abcd", "saved_at": testTime}
		}, codeNotNull},
		{"negative AI reservation", "ai_usage", func(fixture) row {
			return row{"purpose": "scam", "day": testTime.AddDate(0, 0, 1), "reserved_micro_usd": -1}
		}, codeCheck},
		{"negative AI cost", "ai_usage", func(fixture) row {
			return row{"purpose": "scam", "day": testTime.AddDate(0, 0, 2), "cost_micro_usd": -1}
		}, codeCheck},
		{"second Marktplaats account", "marktplaats_account", func(fixture) row {
			return row{"id": false, "account_id": "1", "name": "n", "secret": []byte{1}, "expires_at": testTime}
		}, codeCheck},
		{"email budget row not on the hour", "mail_budget", func(fixture) row { return row{"starts_at": testTime.Add(time.Minute)} }, codeCheck},
		{"negative email budget count", "mail_budget", func(fixture) row { return row{"starts_at": testTime, "sent": -1} }, codeCheck},
		{"lease end without an owner", "scrapers", func(fixture) row { return row{"id": "c", "lease_until": testTime} }, codeCheck},
		{"second app_state row", "app_state", func(fixture) row { return row{} }, codeUnique},
		{"Marktplaats account ID that is not a number", "marktplaats_account", func(fixture) row {
			return row{"account_id": "abc", "name": "n", "secret": []byte{1}, "expires_at": testTime}
		}, codeCheck},
		{"second open negotiation on a listing", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m1") }, codeUnique},
		{"buyer stopped by an unknown way", "buyer_switches", func(f fixture) row {
			return row{"user_id": f.user, "stopped_at": testTime, "stopped_via": "email", "updated_at": testTime}
		}, codeCheck},
		{"unknown buyer notice", "buyer_notices", func(f fixture) row {
			return row{"user_id": f.user, "kind": "hello", "data": map[string]any{}, "created_at": testTime}
		}, codeCheck},
		{"unknown pause reason", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m3").with("paused_at", testTime, "pause_reason", "bored")
		}, codeCheck},
		{"negotiation of an unknown product", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, "0192f3a4-0000-7000-8000-000000000000", "m2")
		}, codeForeignKey},
		{"negotiation on a listing ID that isn't one", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "x2") }, codeCheck},
		{"unknown negotiation state", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m2").with("state", "won") }, codeCheck},
		{"waiting without a state to go back to", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("state", "waiting_for_you")
		}, codeCheck},
		{"a state to go back to while not waiting", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("resume_state", "found")
		}, codeCheck},
		{"final without finished_at", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m2").with("state", "done") }, codeCheck},
		{"finished_at while open", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("finished_at", testTime)
		}, codeCheck},
		{"agreed without a price", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m2").with("state", "agreed") }, codeCheck},
		{"claim without its lease", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("locked_by", "agent")
		}, codeCheck},
		{"rules that aren't an object", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("rules", []any{})
		}, codeCheck},
		{"no rules", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m2").without("rules") }, codeNotNull},
		{"unknown driver", "negotiations", func(f fixture) row { return validNegotiation(f.user, f.watch, "m2").with("driver", "agent") }, codeCheck},
		{"second open question", "approvals", func(f fixture) row { return validApproval(f.negotiation) }, codeUnique},
		{"unknown question kind", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("kind", "money", "status", "expired", "closed_at", testTime)
		}, codeCheck},
		{"question that expires when asked", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("expires_at", testTime, "status", "expired", "closed_at", testTime)
		}, codeCheck},
		{"answered without an answer", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("status", "answered", "closed_at", testTime, "answered_via", "dashboard")
		}, codeCheck},
		{"an answer while open", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("answer", "yes")
		}, codeCheck},
		{"own words with a yes", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("status", "answered", "closed_at", testTime, "answer", "yes", "answered_via", "dashboard", "answer_text", "x")
		}, codeCheck},
		{"unknown channel", "approvals", func(f fixture) row {
			return validApproval(f.negotiation).with("status", "answered", "closed_at", testTime, "answer", "yes", "answered_via", "email")
		}, codeCheck},
		{"event number 0", "negotiation_events", func(f fixture) row { return validEvent(f.negotiation, 0) }, codeCheck},
		{"event number twice", "negotiation_events", func(f fixture) row { return validEvent(f.negotiation, 1) }, codeUnique},
		{"same Marktplaats message twice", "negotiation_events", func(f fixture) row {
			return validEvent(f.negotiation, 2).with("external_id", "x1")
		}, codeUnique},
		{"unknown event kind", "negotiation_events", func(f fixture) row { return validEvent(f.negotiation, 2).with("kind", "call") }, codeCheck},
		{"state event without a state", "negotiation_events", func(f fixture) row { return validEvent(f.negotiation, 2).with("kind", "state") }, codeCheck},
		{"unknown actor", "negotiation_events", func(f fixture) row { return validEvent(f.negotiation, 2).with("actor", "bot") }, codeCheck},
		{"action from another account", "buyer_actions", func(f fixture) row {
			return validAction(f.negotiation, "0192f3a4-0000-7000-8000-000000000000", "k2")
		}, codeForeignKey},
		{"same send key twice", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k1") }, codeUnique},
		{"two actions of an account sending", "buyer_actions", func(f fixture) row {
			return validAction(f.negotiation, f.user, "k2").with("status", "sending",
				"claim_id", "0192f3a4-0000-7000-8000-0000000000dd", "locked_by", "sender-2", "locked_until", testTime)
		}, codeUnique},
		{"sending without a claim", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("status", "sending") }, codeCheck},
		{"sent without finished_at", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("status", "sent") }, codeCheck},
		{"bid without an amount", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("kind", "bid") }, codeCheck},
		{"unknown action kind", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("kind", "order") }, codeCheck},
		{"unknown maker", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("made_by", "seller") }, codeCheck},
		{"same place in the queue twice", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("seq", 1) }, codeUnique},
		{"queue place 0", "buyer_actions", func(f fixture) row { return validAction(f.negotiation, f.user, "k2").with("seq", 0) }, codeCheck},
		{"blanked without up to which event", "negotiations", func(f fixture) row {
			return validNegotiation(f.user, f.watch, "m2").with("state", "lost", "finished_at", testTime, "texts_cleared_at", testTime)
		}, codeCheck},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(context.Background())
			var f fixture
			f.user = mustInsert(t, tx, "users", validUser("taken@example.com"))
			f.watch = mustInsert(t, tx, "watches", validWatch(f.user))
			mustInsert(t, tx, "watch_listings", validListing(f.watch, "m1"))
			mustInsert(t, tx, "alerts", validAlert(f.watch, "m1"))
			mustInsert(t, tx, "seller_messages", validMessage(f.watch, "m1"))
			f.negotiation = mustInsert(t, tx, "negotiations", validNegotiation(f.user, f.watch, "m1"))
			mustInsert(t, tx, "approvals", validApproval(f.negotiation))
			mustInsert(t, tx, "negotiation_events", validEvent(f.negotiation, 1).with("external_id", "x1"))
			mustInsert(t, tx, "buyer_actions", validAction(f.negotiation, f.user, "k1").with("status", "sending",
				"claim_id", "0192f3a4-0000-7000-8000-0000000000cc", "locked_by", "sender", "locked_until", testTime))
			_, err = insert(t.Context(), tx, tc.table, tc.row(f))
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.code {
				t.Errorf("insert into %s error = %v; want SQLSTATE %s", tc.table, err, tc.code)
			}
		})
	}
}

// TestSchemaCascades deletes an account and checks that its watches and
// everything they own go with it, and nothing of another account does.
func TestSchemaCascades(t *testing.T) {
	t.Parallel()
	pool := migratedPool(t)
	ctx := t.Context()
	var watches, negotiations []string
	for _, email := range []string{"gone@example.com", "stays@example.com"} {
		user := mustInsert(t, pool, "users", validUser(email))
		mustInsert(t, pool, "sessions", row{"token_hash": []byte(fmt.Sprintf("%-32s", email))[:32], "user_id": user, "expires_at": testTime})
		watch := mustInsert(t, pool, "watches", validWatch(user))
		item := "m-" + email
		mustInsert(t, pool, "watch_listings", validListing(watch, item))
		mustInsert(t, pool, "watch_deals", validDeal(watch, item))
		mustInsert(t, pool, "watch_searches", row{"watch_id": watch, "search_key": searchKey, "baseline_at": testTime})
		mustInsert(t, pool, "alerts", validAlert(watch, item))
		mustInsert(t, pool, "seller_messages", validMessage(watch, item))
		negotiation := mustInsert(t, pool, "negotiations", validNegotiation(user, watch, "m1"))
		mustInsert(t, pool, "approvals", validApproval(negotiation))
		mustInsert(t, pool, "negotiation_events", validEvent(negotiation, 1))
		mustInsert(t, pool, "buyer_actions", validAction(negotiation, user, "k-"+email))
		watches = append(watches, watch)
		negotiations = append(negotiations, negotiation)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM users WHERE email = 'gone@example.com'"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"watches", "watch_listings", "watch_deals", "watch_searches", "alerts", "seller_messages"} {
		column := "watch_id"
		if table == "watches" {
			column = "id"
		}
		for i, want := range []int{0, 1} {
			var n int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE "+column+" = $1", watches[i]).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Errorf("%s rows of watch %d after deleting the first account = %d, want %d", table, i, n, want)
			}
		}
	}
	for _, table := range []string{"negotiations", "approvals", "negotiation_events", "buyer_actions"} {
		column := "negotiation_id"
		if table == "negotiations" {
			column = "id"
		}
		for i, want := range []int{0, 1} {
			var n int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE "+column+" = $1", negotiations[i]).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Errorf("%s rows of negotiation %d after deleting the first account = %d, want %d", table, i, n, want)
			}
		}
	}
	var sessions int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM sessions").Scan(&sessions); err != nil || sessions != 1 {
		t.Errorf("sessions after deleting one of two accounts = %d, %v; want 1", sessions, err)
	}
}

// TestSchemaUUIDv7 checks that new IDs are version 7 and sort in the order
// the rows were made, which ORDER BY id relies on.
func TestSchemaUUIDv7(t *testing.T) {
	t.Parallel()
	pool := migratedPool(t)
	var ids []string
	for range 20 {
		ids = append(ids, mustInsert(t, pool, "watches", validWatch(nil)))
	}
	for _, id := range ids {
		if id[14] != '7' {
			t.Errorf("watch ID %s is not a version 7 UUID", id)
		}
	}
	rows, err := pool.Query(t.Context(), "SELECT id::text FROM watches ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	sorted, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sorted, ids) {
		t.Errorf("ORDER BY id = %v, want the insert order %v", sorted, ids)
	}
}

// TestSchemaDown rolls 00004 to 00002 back and applies them again, so their Down
// sections drop everything their Up sections make.
func TestSchemaDown(t *testing.T) {
	t.Parallel()
	pool := migratedPool(t)
	ctx := t.Context()
	tables := func() []string {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT tablename::text FROM pg_tables WHERE schemaname = 'public' ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return names
	}
	if got := tables(); !slices.Equal(got, appTables) {
		t.Fatalf("tables after migrate = %v, want %v", got, appTables)
	}
	provider, closeDB, err := newProvider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if _, err = provider.DownTo(ctx, 1); err != nil {
		t.Fatalf("DownTo(1) error = %v", err)
	}
	if got := tables(); len(got) != 0 {
		t.Errorf("tables after rolling back to 00001 = %v, want none", got)
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatalf("Up() after rolling back error = %v", err)
	}
	if got := tables(); !slices.Equal(got, appTables) {
		t.Errorf("tables after migrating again = %v, want %v", got, appTables)
	}
}
