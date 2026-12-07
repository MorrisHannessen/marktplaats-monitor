package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

func roleOf(t *testing.T, s *Store, email string) string {
	t.Helper()
	var role string
	if err := s.DB.QueryRow(t.Context(), `SELECT role FROM users WHERE email = $1`, email).Scan(&role); err != nil {
		t.Fatal(err)
	}
	return role
}

func mustAccount(t *testing.T, s *Store, email string) string {
	t.Helper()
	id, err := s.CreateAccount(email, "long enough password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The old owner login's rows have no account yet.
func ownerRows(t *testing.T, s *Store) (watch, job string) {
	t.Helper()
	w := newWatch(t, s, manualTestConfig())
	execSQL(t, s, `UPDATE watches SET user_id = NULL WHERE id = $1`, w.WatchID)
	if err := s.DB.QueryRow(t.Context(), `INSERT INTO search_jobs (user_id, query) VALUES (NULL, 'ps5') RETURNING id`).Scan(&job); err != nil {
		t.Fatal(err)
	}
	return w.WatchID, job
}

func TestNewAccountsAreNormalUsers(t *testing.T) {
	s := testStore(t)
	mustAccount(t, s, "ann@example.com")
	if role := roleOf(t, s, "ann@example.com"); role != RoleUser {
		t.Fatalf("new account has role %q", role)
	}
}

func TestMakeAdminGivesTheFirstAdminTheOwnersRows(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	if _, err := MakeAdmin(ctx, s.DB, "nobody@example.com"); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("unknown email: %v", err)
	}
	watch, job := ownerRows(t, s)
	first := mustAccount(t, s, "first@example.com")
	mustAccount(t, s, "second@example.com")

	// The email is case-insensitive, like signing in.
	made, err := MakeAdmin(ctx, s.DB, " FIRST@example.com ")
	if err != nil {
		t.Fatal(err)
	}
	if made.Email != "first@example.com" || made.AlreadyAdmin || made.SignedUp.IsZero() || made.Products != 1 || made.PriceChecks != 1 {
		t.Fatalf("%+v", made)
	}
	if role := roleOf(t, s, "first@example.com"); role != RoleAdmin {
		t.Fatalf("role %q", role)
	}
	if owner, _, _, err := s.WatchOwner(ctx, watch); err != nil || owner != first {
		t.Fatalf("watch belongs to %q, %v", owner, err)
	}
	if _, err := s.Queries.GetSearchJob(ctx, db.GetSearchJobParams{ID: job, UserID: UserParam(first)}); err != nil {
		t.Fatalf("price check not moved: %v", err)
	}

	// A second admin gets nothing, and running it again changes nothing.
	second, err := MakeAdmin(ctx, s.DB, "second@example.com")
	if err != nil || second.Products != 0 || second.PriceChecks != 0 || second.AlreadyAdmin {
		t.Fatalf("%+v %v", second, err)
	}
	again, err := MakeAdmin(ctx, s.DB, "first@example.com")
	if err != nil || !again.AlreadyAdmin || again.Products != 0 {
		t.Fatalf("%+v %v", again, err)
	}
}

// Codes made before the account became admin stop working, and an agent can't
// make a new one.
func TestMakeAdminRetiresTelegramCodes(t *testing.T) {
	s := testStore(t)
	user := mustAccount(t, s, "ann@example.com")
	now := time.Now()
	code, _, err := s.NewTelegramCode(t.Context(), user, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MakeAdmin(t.Context(), s.DB, "ann@example.com"); err != nil {
		t.Fatal(err)
	}
	if linked, err := s.LinkTelegramChat(t.Context(), 0, code, 555, "Ann", now); err != nil || linked.Linked {
		t.Errorf("a code made before the account became admin linked a chat: %+v %v", linked, err)
	}
	if _, _, err := s.NewTelegramCodeForAgent(t.Context(), user, AgentCred{KeyID: agentKey(t, s, user, now)}, now); !errors.Is(err, ErrTelegramBrowserOnly) {
		t.Errorf("an agent made a code for an admin: %v", err)
	}
	if _, _, err := s.NewTelegramCode(t.Context(), user, now); err != nil {
		t.Errorf("the browser's code: %v", err)
	}
}

// A chat linked while the account was a normal one is unlinked when it becomes
// admin, and a second make-admin leaves the new chat alone.
func TestMakeAdminUnlinksTelegram(t *testing.T) {
	s := testStore(t)
	user := mustAccount(t, s, "ann@example.com")
	chats := func() (n int) {
		t.Helper()
		if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM telegram_chats WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	link := func() {
		t.Helper()
		execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Ann', now())`, user)
	}
	link()
	made, err := MakeAdmin(t.Context(), s.DB, "ann@example.com")
	if err != nil || !made.TelegramUnlinked || chats() != 0 {
		t.Fatalf("%+v %v, %d chats", made, err, chats())
	}
	link()
	if made, err := MakeAdmin(t.Context(), s.DB, "ann@example.com"); err != nil || made.TelegramUnlinked || chats() != 1 {
		t.Fatalf("again: %+v %v", made, err)
	}
}

// An account has one open price check at most, so the owner's open one cannot
// move to an account that has one too. Nothing changes, and it can be run again.
func TestMakeAdminWaitsForAnOpenPriceCheck(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	_, job := ownerRows(t, s)
	user := mustAccount(t, s, "busy@example.com")
	execSQL(t, s, `INSERT INTO search_jobs (user_id, query) VALUES ($1, 'mac mini')`, user)
	if _, err := MakeAdmin(ctx, s.DB, "busy@example.com"); err == nil || !strings.Contains(err.Error(), "price check is running") {
		t.Fatalf("got %v", err)
	}
	if role := roleOf(t, s, "busy@example.com"); role != RoleUser {
		t.Fatal("the failed command changed the role")
	}
	execSQL(t, s, `UPDATE search_jobs SET status = 'failed', started_at = now(), finished_at = now() WHERE id = $1`, job)
	if made, err := MakeAdmin(ctx, s.DB, "busy@example.com"); err != nil || made.PriceChecks != 1 {
		t.Fatalf("%+v %v", made, err)
	}
}

// A normal account gets no message drafts, and the scrapers go by a watch's
// settings. So demoting an admin turns them off everywhere, cancels the open ones,
// and an archived product can't bring them back. Alerts go to the account's own
// chat, so those stay. Another admin's products stay as they are.
func TestRemoveAdminRevokesMessageDraftsAndKeepsAlerts(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	removed := mustAccount(t, s, "removed@example.com")
	kept := mustAccount(t, s, "kept@example.com")
	for _, email := range []string{"removed@example.com", "kept@example.com"} {
		if _, err := MakeAdmin(ctx, s.DB, email); err != nil {
			t.Fatal(err)
		}
	}
	cfg := manualTestConfig()
	cfg.Messaging = config.DefaultMessaging()
	cfg.Messaging.Mode = "drafts"
	cfg.Notifications.Enabled = true
	now := time.Now()
	watchOf := func(user, item string) *Store {
		t.Helper()
		id, err := s.CreateWatch(ctx, s.Queries, cfg, user)
		if err != nil {
			t.Fatal(err)
		}
		w := s.ForWatch(id)
		mustRecord(t, w, nil, cfg, now)
		mustRecord(t, w, []marktplaats.Product{sample(item, 20000)}, cfg, now.Add(time.Second))
		return w
	}
	active, archived, other := watchOf(removed, "m1"), watchOf(removed, "m2"), watchOf(kept, "m3")
	execSQL(t, s, `UPDATE watches SET archived_at = now() WHERE id = $1`, archived.WatchID)
	plain := newWatchOf(t, s, removed)
	revisionOf := func(w string) (revision int64) {
		t.Helper()
		if err := s.DB.QueryRow(ctx, `SELECT revision FROM watches WHERE id = $1`, w).Scan(&revision); err != nil {
			t.Fatal(err)
		}
		return revision
	}
	before := revisionOf(plain)

	out, err := RemoveAdmin(ctx, s.DB, "removed@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if out.NotAdmin || out.Products != 2 || out.DraftsOff != 2 {
		t.Fatalf("%+v", out)
	}
	for name, w := range map[string]string{"active": active.WatchID, "archived": archived.WatchID} {
		var alerts bool
		var mode string
		var pending, drafts int
		if err := s.DB.QueryRow(ctx, `SELECT alerts_enabled, message_mode,
			(SELECT count(*) FROM alerts a WHERE a.watch_id = w.id AND a.state = 'pending'),
			(SELECT count(*) FROM seller_messages m WHERE m.watch_id = w.id AND m.state = 'draft')
			FROM watches w WHERE id = $1`, w).Scan(&alerts, &mode, &pending, &drafts); err != nil {
			t.Fatal(err)
		}
		if !alerts || mode != "off" || pending != 1 || drafts != 0 {
			t.Errorf("%s: alerts %v, drafts mode %q, %d pending alerts, %d open drafts", name, alerts, mode, pending, drafts)
		}
	}
	// A check or a save that read the old settings throws its work away.
	if revisionOf(plain) != before+1 {
		t.Error("the revision of a product without drafts stayed the same")
	}
	if pending, err := other.Pending(); err != nil || len(pending) != 1 {
		t.Errorf("another admin's alert: %d, %v", len(pending), err)
	}
	if items, err := s.SellerMessages(ctx, other.WatchID, ""); err != nil || len(items) != 1 || items[0].State != "draft" {
		t.Errorf("another admin's draft: %+v, %v", items, err)
	}
}

func newWatchOf(t *testing.T, s *Store, user string) string {
	t.Helper()
	id, err := s.CreateWatch(t.Context(), s.Queries, manualTestConfig(), user)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// Two commands at once cannot remove the last two admins, and removing the only
// one while it is being made an admin cannot leave none.
func TestRoleCommandsTakeTurns(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	emails := []string{"a@example.com", "b@example.com"}
	for _, email := range emails {
		mustAccount(t, s, email)
		if _, err := MakeAdmin(ctx, s.DB, email); err != nil {
			t.Fatal(err)
		}
	}
	errs := make([]error, len(emails))
	var wg sync.WaitGroup
	for i, email := range emails {
		wg.Go(func() { _, errs[i] = RemoveAdmin(ctx, s.DB, email) })
	}
	wg.Wait()
	if left, err := s.Queries.CountAdmins(ctx); err != nil || left != 1 {
		t.Fatalf("%d admins left, %v; errors %v", left, err, errs)
	}
	if !errors.Is(errors.Join(errs...), ErrLastAdmin) {
		t.Fatalf("errors %v, want one ErrLastAdmin", errs)
	}

	mustAccount(t, s, "c@example.com")
	for range 5 {
		wg.Go(func() { _, _ = MakeAdmin(ctx, s.DB, "c@example.com") })
		wg.Go(func() { _, _ = RemoveAdmin(ctx, s.DB, "c@example.com") })
		wg.Wait()
		if left, err := s.Queries.CountAdmins(ctx); err != nil || left < 1 {
			t.Fatalf("%d admins left, %v", left, err)
		}
	}
}

func TestMakeAdminRemovesSessionsWithoutAnAccount(t *testing.T) {
	s := testStore(t)
	mustAccount(t, s, "first@example.com")
	execSQL(t, s, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (sha256('owner'), NULL, now() + interval '1 day')`)
	if _, err := MakeAdmin(t.Context(), s.DB, "first@example.com"); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE user_id IS NULL`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d sessions without an account, %v", left, err)
	}
}

func TestRemoveAdminKeepsTheLastOne(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	if _, err := RemoveAdmin(ctx, s.DB, "nobody@example.com"); err == nil {
		t.Fatal("unknown email accepted")
	}
	first := mustAccount(t, s, "first@example.com")
	mustAccount(t, s, "second@example.com")
	if removed, err := RemoveAdmin(ctx, s.DB, "first@example.com"); err != nil || !removed.NotAdmin {
		t.Fatalf("%+v %v", removed, err)
	}
	for _, email := range []string{"first@example.com", "second@example.com"} {
		if _, err := MakeAdmin(ctx, s.DB, email); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateWatch(ctx, s.Queries, manualTestConfig(), first); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveAdmin(ctx, s.DB, "first@example.com")
	if err != nil || removed.NotAdmin || removed.Products != 1 {
		t.Fatalf("%+v %v", removed, err)
	}
	if role := roleOf(t, s, "first@example.com"); role != RoleUser {
		t.Fatalf("role %q", role)
	}
	if n, err := s.CountUserWatches(ctx, first); err != nil || n != 1 {
		t.Fatalf("the removed admin has %d products, %v", n, err)
	}
	if _, err := RemoveAdmin(ctx, s.DB, "second@example.com"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("removed the last admin: %v", err)
	}
	if role := roleOf(t, s, "second@example.com"); role != RoleAdmin {
		t.Fatalf("role %q", role)
	}
}
