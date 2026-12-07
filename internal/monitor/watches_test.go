package monitor

import (
	"errors"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

func addWatch(t *testing.T, f *Fleet, query string) *Manager {
	t.Helper()
	cfg := manualTestConfig()
	cfg.Search.Query = query
	v, err := f.CreateFor(cfg, testAdmin(t, f.Primary.Store), nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.Lookup(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWatchHistoryBaselinesOutboxAndPriceDropsAreIsolated(t *testing.T) {
	f := testFleet(t)
	a := f.Primary
	b := addWatch(t, f, "ps5")
	cfg := manualTestConfig()
	cfg.Notifications.Enabled = true
	cfg.Monitor.NotifyExisting = true
	cfg.Notifications.NotifyOnPriceDrop = true
	now := time.Now()
	ra := mustRecord(t, a.Store, []marktplaats.Product{sample("m1", 25000)}, cfg, now)
	rb := mustRecord(t, b.Store, []marktplaats.Product{sample("m1", 25000)}, cfg, now)
	if ra.New != 1 || rb.New != 1 || ra.Queued != 1 || rb.Queued != 1 || !ra.Baseline || !rb.Baseline {
		t.Fatalf("watches interfered: %+v %+v", ra, rb)
	}
	pa, _ := a.Store.Pending()
	pb, _ := b.Store.Pending()
	if len(pa) != 1 || len(pb) != 1 {
		t.Fatal("outbox not scoped")
	}
	// Event keys name the listing, not the watch: finishing one watch's alert
	// leaves another watch's alert with the same key alone.
	c := addWatch(t, f, "other")
	if err := c.Store.Finish(pb[0].EventID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	pb, _ = b.Store.Pending()
	if len(pb) != 1 {
		t.Fatal("another watch cancelled this alert")
	}
	notifier := &fakeNotifier{}
	if err := flush(a.Store, cfg, notifier, now); err != nil {
		t.Fatal(err)
	}
	pb, _ = b.Store.Pending()
	if len(pb) != 1 || notifier.Calls != 1 {
		t.Fatal("flushing one watch affected another")
	}
	mustRecord(t, a.Store, []marktplaats.Product{sample("m1", 20000)}, cfg, now.Add(time.Minute))
	products, _ := b.Store.Products(10, 0)
	if len(products) != 1 || *products[0].PriceCents != 25000 || products[0].ID != "m1" {
		t.Fatal("product payload leaked between watches")
	}
	again := mustRecord(t, b.Store, []marktplaats.Product{sample("m1", 25000)}, cfg, now.Add(time.Minute))
	if again.New != 0 || again.Queued != 0 || again.Baseline {
		t.Fatal("deduplication lost within a watch")
	}
}

func TestWatchCRUDPersistenceArchiveAndUndo(t *testing.T) {
	f := testFleet(t)
	b := addWatch(t, f, "steam deck")
	v := mustView(t, b)
	v.Config.Notifications.MaxPrice = ptr(marktplaats.Money(24999))
	updated, err := b.Update(v.Config, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if mustView(t, f.Primary).Config.Notifications.MaxPrice != nil {
		t.Fatal("editing B changed A")
	}
	if _, err = b.Update(v.Config, v.Revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale write accepted")
	}
	if err = f.Archive(v.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Lookup(v.ID); !errors.Is(err, ErrWatchNotFound) {
		t.Fatal("archived watch still active")
	}
	if _, err = b.Update(updated.Config, updated.Revision+1); !errors.Is(err, ErrWatchNotFound) {
		t.Fatal("old handle revived archived watch")
	}
	admin := testAdmin(t, f.Primary.Store)
	if f.OwnerOf(v.ID) != admin.ID || f.OwnerOf("not-a-watch") != "" || f.OwnerOf(upperUUID(v.ID)) != "" {
		t.Fatal("owner of an archived, unknown or respelled watch")
	}
	other := store.Account{ID: "0192f3a4-0000-7000-8000-000000000001", Role: store.RoleAdmin}
	if _, err = f.Restore(v.ID, updated.Revision+1, other, nil); !errors.Is(err, ErrWatchNotFound) {
		t.Fatal("restored another account's watch", err)
	}
	restored, err := f.Restore(v.ID, updated.Revision+1, admin, nil)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Config.Monitor.Enabled || *restored.Config.Notifications.MaxPrice != 24999 {
		t.Fatal("restore lost settings or started watch")
	}
	view, err := NewFleet(f.Primary).DashboardFor(admin)
	if err != nil || len(view.Watches) != 2 {
		t.Fatal("watch list did not persist", err)
	}
}

func upperUUID(id string) string {
	b := []byte(id)
	for i, c := range b {
		if c >= 'a' && c <= 'f' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

// Nothing is kept in memory: a second web copy sees, and changes, what the
// first one made.
func TestTwoWebCopiesShareTheWatches(t *testing.T) {
	first := testFleet(t)
	b := addWatch(t, first, "bicycle")
	second := NewFleet(&Manager{Store: reopen(t, first.Primary.Store)})
	admin := testAdmin(t, first.Primary.Store)
	other, err := second.Owned(b.Store.WatchID, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Owned(b.Store.WatchID, "0192f3a4-0000-7000-8000-000000000001"); !errors.Is(err, ErrWatchNotFound) {
		t.Fatal("another account's watch was found", err)
	}
	v := mustView(t, other)
	v.Config.Monitor.Enabled = true
	if _, err := other.Update(v.Config, v.Revision); err != nil {
		t.Fatal(err)
	}
	if !mustView(t, b).Config.Monitor.Enabled {
		t.Fatal("the first copy did not see the change")
	}
	if _, err := b.Update(v.Config, v.Revision); !errors.Is(err, store.ErrConflict) {
		t.Fatal("stale write from the first copy accepted", err)
	}
	dashboard, err := second.DashboardFor(admin)
	if err != nil || len(dashboard.Watches) != 2 {
		t.Fatal(dashboard, err)
	}
}

// Two requests at once cannot both pass the per-account limit.
func TestWatchLimitsHoldUnderConcurrency(t *testing.T) {
	f := testFleet(t)
	user := normalAccount(t, f, "limits@example.com")
	cfg := manualTestConfig()
	for range accountWatchLimit - 1 {
		if _, err := f.CreateFor(cfg, user, nil); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { _, errs[i] = f.CreateFor(cfg, user, nil) })
	}
	wg.Wait()
	created := 0
	for _, err := range errs {
		if err == nil {
			created++
		}
	}
	if n, _ := f.Primary.Store.CountUserWatches(t.Context(), user.ID); created != 1 || n != accountWatchLimit {
		t.Fatalf("created %d at once, account has %d watches", created, n)
	}
}

func normalAccount(t *testing.T, f *Fleet, email string) store.Account {
	t.Helper()
	id, err := f.Primary.Store.CreateAccount(email, "long enough password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	return store.Account{ID: id, Email: email, Role: store.RoleUser}
}

// manyProducts is an account that may follow several products: an admin of
// its own, since a normal account follows one (#15). Alerts go to each
// account's own chat whatever its role.
func manyProducts(t *testing.T, f *Fleet, email string) store.Account {
	t.Helper()
	account := normalAccount(t, f, email)
	execSQL(t, f.Primary.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, account.ID)
	account.Role = store.RoleAdmin
	return account
}

// Archiving a product, adding a new one and restoring the old one must not get
// around the limit. Restoring below the limit works as before.
func TestRestoreCountsAgainstTheAccountLimit(t *testing.T) {
	f := testFleet(t)
	user := normalAccount(t, f, "restore@example.com")
	cfg := manualTestConfig()
	first, err := f.CreateFor(cfg, user, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Archive(first.ID, first.Revision); err != nil {
		t.Fatal(err)
	}
	for range accountWatchLimit {
		if _, err = f.CreateFor(cfg, user, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = f.Restore(first.ID, first.Revision+1, user, nil); !errors.Is(err, ErrWatchLimit) {
		t.Fatalf("restored past the limit: %v", err)
	}
	if n, _ := f.Primary.Store.CountUserWatches(t.Context(), user.ID); n != accountWatchLimit {
		t.Fatalf("account has %d watches", n)
	}
	watches, err := f.DashboardFor(user)
	if err != nil {
		t.Fatal(err)
	}
	last := watches.Watches[0]
	if err = f.Archive(last.ID, last.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Restore(first.ID, first.Revision+1, user, nil); err != nil {
		t.Fatalf("restore below the limit: %v", err)
	}
}

// Admins have no limit of their own; the service-wide cap still applies.
func TestAdminsHaveNoAccountLimit(t *testing.T) {
	f := testFleet(t)
	admin := testAdmin(t, f.Primary.Store)
	cfg := manualTestConfig()
	// testFleet's own watch counts too.
	for range maxWatches - 1 {
		if _, err := f.CreateFor(cfg, admin, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.CreateFor(cfg, admin, nil); err == nil {
		t.Fatal("an admin went past the service-wide cap")
	}
}

// Alerts go by the account's own chat, for every role. Message drafts and the
// shared bot stay with the admins.
func TestAccountRulesFollowTheRole(t *testing.T) {
	f := testFleet(t)
	st := f.Primary.Store
	admin := testAdmin(t, st)
	user := normalAccount(t, f, "rules@example.com")
	if _, err := st.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg := manualTestConfig()
	cfg.Notifications.Enabled = true
	for i, account := range []store.Account{user, admin} {
		if _, err := f.CreateFor(cfg, account, nil); !errors.Is(err, store.ErrNoTelegramChat) {
			t.Fatalf("%s turned alerts on without a chat: %v", account.Email, err)
		}
		linkChat(t, st, account.ID, int64(500+i))
		if _, err := f.CreateFor(cfg, account, nil); err != nil {
			t.Fatalf("%s: %v", account.Email, err)
		}
	}
	drafts := manualTestConfig()
	drafts.Messaging.Mode = "drafts"
	if _, err := f.CreateFor(drafts, user, nil); err == nil {
		t.Fatal("a normal account turned on message drafts")
	}
	execSQL(t, st, `UPDATE telegram_chats SET blocked_at = now() WHERE user_id = $1`, user.ID)
	view, err := f.DashboardFor(user)
	if err != nil {
		t.Fatal(err)
	}
	if view.Telegram != (store.TelegramInfo{}) {
		t.Fatalf("a normal account sees the shared bot: %+v", view.Telegram)
	}
	view, err = f.DashboardFor(admin)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Telegram.Ready || !view.Telegram.TokenConfigured || view.Telegram.Bot != "TestBot" || view.Telegram.LinkedChats != 2 || view.Telegram.BlockedChats != 1 {
		t.Fatalf("an admin doesn't see the shared bot: %+v", view.Telegram)
	}
	execSQL(t, st, `UPDATE telegram_chats SET blocked_at = NULL WHERE user_id = $1`, user.ID)
	view, err = f.DashboardFor(user)
	if err != nil || !view.Telegram.Ready || view.Telegram.TokenConfigured || view.Telegram.Bot != "" || view.Telegram.LinkedChats != 0 {
		t.Fatalf("a normal account's own link: %+v %v", view.Telegram, err)
	}
	if len(view.Watches) != 1 || !view.Watches[0].Telegram.Ready {
		t.Fatalf("%+v", view.Watches)
	}
}

// A normal account follows one product; a swap stops it and starts another in
// one step, and undoing the swap swaps back (#15).
func TestSwapReplacesTheProduct(t *testing.T) {
	f := testFleet(t)
	user := normalAccount(t, f, "swap@example.com")
	other := normalAccount(t, f, "other@example.com")
	cfg := manualTestConfig()
	cfg.Search.Query = "ps5 slim"
	first, err := f.CreateFor(cfg, user, nil)
	if err != nil {
		t.Fatal(err)
	}
	next := manualTestConfig()
	next.Search.Query = "iphone 15 pro"
	if _, err = f.CreateFor(next, user, nil); !errors.Is(err, ErrWatchLimit) {
		t.Fatalf("a second product: %v, want the limit", err)
	}
	// Nothing changes when the swap fails: a stale revision, a watch of
	// another account, or a new product that isn't valid.
	if _, err = f.CreateFor(next, user, &Replace{ID: first.ID, Revision: first.Revision + 5}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a stale revision: %v", err)
	}
	theirs, err := f.CreateFor(cfg, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.CreateFor(next, user, &Replace{ID: theirs.ID, Revision: theirs.Revision}); !errors.Is(err, ErrWatchNotFound) {
		t.Fatalf("another account's product: %v", err)
	}
	invalid := next
	invalid.Search.Query = ""
	if _, err = f.CreateFor(invalid, user, &Replace{ID: first.ID, Revision: first.Revision}); err == nil {
		t.Fatal("an invalid product replaced the first")
	}
	if _, err = f.Lookup(first.ID); err != nil {
		t.Fatalf("the first product after failed swaps: %v", err)
	}
	swapped, err := f.CreateFor(next, user, &Replace{ID: first.ID, Revision: first.Revision})
	if err != nil {
		t.Fatalf("swap: %v", err)
	}
	dashboard, err := f.DashboardFor(user)
	if err != nil || len(dashboard.Watches) != 1 || dashboard.Watches[0].ID != swapped.ID || dashboard.Limit == nil || *dashboard.Limit != 1 {
		t.Fatalf("after the swap: %+v %v", dashboard.Watches, err)
	}
	// Undo: the first comes back, the new one stops.
	back, err := f.Restore(first.ID, first.Revision+1, user, &Replace{ID: swapped.ID, Revision: swapped.Revision})
	if err != nil || back.Config.Search.Query != "ps5 slim" {
		t.Fatalf("undo: %+v %v", back, err)
	}
	if _, err = f.Lookup(swapped.ID); !errors.Is(err, ErrWatchNotFound) {
		t.Fatalf("the swapped-in product after the undo: %v", err)
	}
	if n, _ := f.Primary.Store.CountUserWatches(t.Context(), user.ID); n != 1 {
		t.Fatalf("%d products after the undo", n)
	}
	if admin, _ := f.DashboardFor(testAdmin(t, f.Primary.Store)); admin.Limit != nil {
		t.Fatalf("an admin's limit %v, want none", *admin.Limit)
	}
}
