package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/testkit"
)

// payingRules are rules that pay without a yes.
func payingRules() config.BuyRules {
	r := config.DefaultBuyRules()
	r.Mode, r.Shipping.Allowed, r.PayWithoutYes = config.BuyModeAuto, true, true
	most := int64(30000)
	r.Price.MaxCents = &most
	return r
}

func i18nKey(err error) string {
	if e, ok := errors.AsType[*i18n.Error](err); ok {
		return e.Key
	}
	return ""
}

func TestBuyRulesStartOffAndSave(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := newWatchOf(t, s, admin)
	view, err := s.BuyRules(ctx, watch, admin)
	if err != nil || view.Rules != config.DefaultBuyRules() || view.Rules.On() || view.Revision != 1 || view.Defaults != config.DefaultBuyRules() {
		t.Fatalf("a new product: %+v, %v", view, err)
	}
	rules := config.DefaultBuyRules()
	rules.Mode, rules.Tone = config.BuyModeAsk, "kort"
	saved, err := s.SaveBuyRules(ctx, watch, admin, rules, 1)
	if err != nil || !reflect.DeepEqual(saved.Rules, rules) || saved.Revision != 2 {
		t.Fatalf("saved: %+v, %v", saved, err)
	}
	// The full form is stored, not only what differs from the defaults.
	var stored string
	if err := s.DB.QueryRow(ctx, `SELECT buy_rules::text FROM watches WHERE id = $1`, watch).Scan(&stored); err != nil || !strings.Contains(stored, `"step_cents": 500`) {
		t.Fatalf("stored %s, %v", stored, err)
	}
	if _, err := s.SaveBuyRules(ctx, watch, admin, rules, 1); !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("a stale save: %v", err)
	}
	// Another admin's product, or one that doesn't exist, isn't there.
	other, err := s.CreateAccount("ander@voorbeeld.nl", "long enough password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, other)
	for _, c := range [][2]string{{watch, other}, {"0192f3a4-0000-7000-8000-000000000009", admin}} {
		if _, err := s.BuyRules(ctx, c[0], c[1]); !errors.Is(err, ErrBuyRulesProduct) {
			t.Errorf("read %v: %v", c, err)
		}
		if _, err := s.SaveBuyRules(ctx, c[0], c[1], rules, 2); !errors.Is(err, ErrBuyRulesProduct) {
			t.Errorf("save %v: %v", c, err)
		}
	}
	// Invalid rules never reach the database.
	bad := rules
	bad.Mode = "maybe"
	if _, err := s.SaveBuyRules(ctx, watch, admin, bad, 2); i18nKey(err) != "buy.mode" {
		t.Fatalf("invalid: %v", err)
	}
	// Stored rules this build can't read are off.
	execSQL(t, s, `UPDATE watches SET buy_rules = '{"version": 9, "mode": "auto"}' WHERE id = $1`, watch)
	if view, err := s.BuyRules(ctx, watch, admin); err != nil || view.Rules.On() {
		t.Fatalf("newer rules: %+v, %v", view, err)
	}
}

// Saving a product's other settings, checking it now, and pausing it keep
// its Koopregels; archiving switches them off, and restoring keeps them off.
func TestBuyRulesAndTheProduct(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := s.ForWatch(newWatchOf(t, s, admin))
	if _, err := s.SaveBuyerAccount(ctx, admin, capped(), 0); err != nil {
		t.Fatal(err)
	}
	rules := payingRules()
	if _, err := s.SaveBuyRules(ctx, watch.WatchID, admin, rules, 1); err != nil {
		t.Fatal(err)
	}
	cfg, revision, err := watch.LoadSettings(manualTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Search.Query, cfg.Monitor.Enabled = "switch 2", false
	if revision, err = watch.SaveSettings(cfg, revision); err != nil {
		t.Fatal(err)
	}
	if err := watch.RequestCheck(ctx); err != nil {
		t.Fatal(err)
	}
	if view, err := s.BuyRules(ctx, watch.WatchID, admin); err != nil || !reflect.DeepEqual(view.Rules, rules) || view.Revision != 2 {
		t.Fatalf("after the settings: %+v, %v", view, err)
	}
	if err := watch.ArchiveWatch(ctx, revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuyRules(ctx, watch.WatchID, admin); !errors.Is(err, ErrBuyRulesProduct) {
		t.Fatalf("an archived product: %v", err)
	}
	// Archived, it no longer keeps the spend cap in use.
	if _, err := s.SaveBuyerAccount(ctx, admin, config.DefaultBuyerAccount(), 1); err != nil {
		t.Fatalf("clearing the cap after archiving: %v", err)
	}
	if err := watch.RestoreWatch(ctx, revision+1); err != nil {
		t.Fatal(err)
	}
	view, err := s.BuyRules(ctx, watch.WatchID, admin)
	if err != nil || view.Rules.On() || view.Rules.PayWithoutYes || view.Revision != 4 || view.Rules.Pickup != rules.Pickup || *view.Rules.Price.MaxCents != 30000 {
		t.Fatalf("restored: %+v, %v", view, err)
	}
}

func capped() config.BuyerAccount {
	a := config.DefaultBuyerAccount()
	week := int64(50000)
	a.SpendCapWeekCents = &week
	return a
}

// Paying without a yes needs a spend cap, both ways round.
func TestBuyRulesSpendCap(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	first, second := newWatchOf(t, s, admin), newWatchOf(t, s, admin)
	execSQL(t, s, `UPDATE watches SET query = 'steam deck' WHERE id = $1`, second)
	if _, err := s.SaveBuyRules(ctx, first, admin, payingRules(), 1); !errors.Is(err, ErrBuyPayNeedsCap) {
		t.Fatalf("paying without a cap: %v", err)
	}
	view, err := s.BuyerAccount(ctx, admin)
	if err != nil || view.Revision != 0 || view.Settings.HasSpendCap() || view.Settings.PickupTimes == nil {
		t.Fatalf("no account rules yet: %+v, %v", view, err)
	}
	account, err := s.SaveBuyerAccount(ctx, admin, capped(), 0)
	if err != nil || account.Revision != 1 || !account.Settings.HasSpendCap() {
		t.Fatalf("first save: %+v, %v", account, err)
	}
	if _, err := s.SaveBuyerAccount(ctx, admin, capped(), 0); !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("a second first save: %v", err)
	}
	for _, watch := range []string{first, second} {
		if _, err := s.SaveBuyRules(ctx, watch, admin, payingRules(), 1); err != nil {
			t.Fatal(err)
		}
	}
	// The query reads what Go saved.
	paying, err := s.Queries.ProductsPayingWithoutYes(ctx, UserParam(admin))
	if err != nil || len(paying) != 2 {
		t.Fatalf("paying products: %+v, %v", paying, err)
	}
	cleared := capped()
	cleared.SpendCapWeekCents = nil
	cleared.FirstName = "Sanne"
	_, err = s.SaveBuyerAccount(ctx, admin, cleared, 1)
	if e, ok := errors.AsType[*i18n.Error](err); !ok || e.Key != "buy.cap_in_use" || !strings.Contains(e.Text(i18n.EN), "steam deck") {
		t.Fatalf("clearing the cap in use: %v", err)
	}
	// With the products no longer paying, the cap can go.
	for _, watch := range []string{first, second} {
		if _, err := s.SaveBuyRules(ctx, watch, admin, config.DefaultBuyRules(), 2); err != nil {
			t.Fatal(err)
		}
	}
	if account, err = s.SaveBuyerAccount(ctx, admin, cleared, 1); err != nil || account.Revision != 2 || account.Settings.FirstName != "Sanne" || account.Settings.HasSpendCap() {
		t.Fatalf("cleared: %+v, %v", account, err)
	}
	if _, err := s.SaveBuyerAccount(ctx, admin, cleared, 1); !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("a stale save: %v", err)
	}
}

// buyRulesOf reads a product's stored rules as the strict read does,
// archived or not.
func buyRulesOf(t *testing.T, s *Store, watch string) (config.BuyRules, int64) {
	t.Helper()
	var raw []byte
	var revision int64
	if err := s.DB.QueryRow(t.Context(), `SELECT buy_rules, buy_rules_revision FROM watches WHERE id = $1`, watch).Scan(&raw, &revision); err != nil {
		t.Fatal(err)
	}
	r, err := config.ReadBuyRules(raw)
	if err != nil {
		t.Fatalf("stored rules %s: %v", raw, err)
	}
	return r, revision
}

// Deleting an account switches its products' Koopregels off, also one an
// older build archived with them on, and restoring it keeps them off.
func TestBuyRulesAccountDeleteAndRestore(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	watch, older, never := newWatchOf(t, s, user), newWatchOf(t, s, user), newWatchOf(t, s, user)
	// Saved while the account was an admin; a normal account can't save them.
	paying, err := json.Marshal(payingRules())
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE watches SET buy_rules = $2 WHERE id = $1 OR id = $3`, watch, paying, older)
	execSQL(t, s, `UPDATE watches SET archived_at = now() - interval '1 day' WHERE id = $1`, older)
	execSQL(t, s, `INSERT INTO buyer_accounts (user_id, settings) VALUES ($1, '{"version": 1, "spend_cap_week_cents": 50000}')`, user)
	if _, err := s.DeleteAccount(ctx, user, addSession(t, s, user, 3), testSite, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{watch, older, never} {
		// The never-saved product's merged JSON reads cleanly too.
		if r, revision := buyRulesOf(t, s, id); r.On() || r.PayWithoutYes || revision != 2 {
			t.Fatalf("deleted %s: %+v, revision %d", id, r, revision)
		}
	}
	if paying, err := s.Queries.ProductsPayingWithoutYes(ctx, UserParam(user)); err != nil || len(paying) != 0 {
		t.Fatalf("still paying: %v, %v", paying, err)
	}
	// The restore of a sign-in (monitor.restore) brings the products back.
	var deleted time.Time
	if err := s.DB.QueryRow(ctx, `SELECT deleted_at FROM users WHERE id = $1`, user).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	watches, err := s.Queries.WatchesArchivedAt(ctx, db.WatchesArchivedAtParams{UserID: &user, ArchivedAt: &deleted})
	if err != nil || len(watches) != 2 {
		t.Fatalf("archived with the account: %v, %v", watches, err)
	}
	if n, err := s.Queries.RestoreArchivedWatch(ctx, watch); err != nil || n != 1 {
		t.Fatalf("restore: %d, %v", n, err)
	}
	r, revision := buyRulesOf(t, s, watch)
	if r.On() || r.PayWithoutYes || revision != 3 || *r.Price.MaxCents != 30000 {
		t.Fatalf("restored: %+v, revision %d", r, revision)
	}
}

// A product an older build archived kept its rules on; restoring it switches
// them off.
func TestBuyRulesRestoreAfterAnOlderArchive(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := s.ForWatch(newWatchOf(t, s, admin))
	if _, err := s.SaveBuyerAccount(ctx, admin, capped(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(ctx, watch.WatchID, admin, payingRules(), 1); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE watches SET archived_at = now(), revision = revision + 1 WHERE id = $1`, watch.WatchID)
	// Archived with pay on, it keeps the cap in use.
	if _, err := s.SaveBuyerAccount(ctx, admin, config.DefaultBuyerAccount(), 1); i18nKey(err) != "buy.cap_in_use" {
		t.Fatalf("clearing the cap: %v", err)
	}
	if err := watch.RestoreWatch(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if r, _ := buyRulesOf(t, s, watch.WatchID); r.On() || r.PayWithoutYes {
		t.Fatalf("restored: %+v", r)
	}
}

// Removing an admin switches their Koopregels off, as it does message drafts.
func TestBuyRulesOffWhenNoLongerAdmin(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	testkit.Admin(t, s.DB)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, err := MakeAdmin(ctx, s.DB, "ik@voorbeeld.nl"); err != nil {
		t.Fatal(err)
	}
	watch := newWatchOf(t, s, user)
	if _, err := s.SaveBuyerAccount(ctx, user, capped(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(ctx, watch, user, payingRules(), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveAdmin(ctx, s.DB, "ik@voorbeeld.nl"); err != nil {
		t.Fatal(err)
	}
	if r, revision := buyRulesOf(t, s, watch); r.On() || r.PayWithoutYes || revision != 3 {
		t.Fatalf("no longer admin: %+v, revision %d", r, revision)
	}
}

// Both saves wait for the account's lock and read the other side after it:
// a product saved while the account gets its cap sees the cap, and caps
// cleared while a product starts paying are refused.
func TestBuyRulesSavesTakeTurns(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := newWatchOf(t, s, admin)
	paying, err := json.Marshal(payingRules())
	if err != nil {
		t.Fatal(err)
	}
	capJSON, err := json.Marshal(capped())
	if err != nil {
		t.Fatal(err)
	}
	hold := func(write string, args ...any) func() {
		t.Helper()
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// A failing test lets go too, so the database can be dropped.
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		if err := s.Queries.WithTx(tx).LockBuyRules(ctx, admin); err != nil {
			t.Fatal(err)
		}
		return func() {
			if _, err := tx.Exec(ctx, write, args...); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	waits := func(done chan error) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("saved while the lock was held: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
	}

	release := hold(`INSERT INTO buyer_accounts (user_id, settings) VALUES ($1, $2)`, admin, capJSON)
	done := make(chan error, 1)
	go func() {
		_, err := s.SaveBuyRules(ctx, watch, admin, payingRules(), 1)
		done <- err
	}()
	waits(done)
	release()
	if err := <-done; err != nil {
		t.Fatalf("a product saved after the cap came: %v", err)
	}

	if _, err := s.SaveBuyRules(ctx, watch, admin, config.DefaultBuyRules(), 2); err != nil {
		t.Fatal(err)
	}
	release = hold(`UPDATE watches SET buy_rules = $2 WHERE id = $1`, watch, paying)
	go func() {
		_, err := s.SaveBuyerAccount(ctx, admin, config.DefaultBuyerAccount(), 1)
		done <- err
	}()
	waits(done)
	release()
	if err := <-done; i18nKey(err) != "buy.cap_in_use" {
		t.Fatalf("caps cleared while a product started paying: %v", err)
	}
}

// A save checks, holding the account's row, that the account is still an
// admin: one that passed the route's check before a demotion can't put the
// rules back on after it.
func TestBuyRulesSaveAfterDemotion(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	testkit.Admin(t, s.DB)
	user := newAccount(t, s, "ik@voorbeeld.nl", "old password 123", i18n.NL)
	if _, err := MakeAdmin(ctx, s.DB, "ik@voorbeeld.nl"); err != nil {
		t.Fatal(err)
	}
	watch := newWatchOf(t, s, user)
	if _, err := s.SaveBuyerAccount(ctx, user, capped(), 0); err != nil {
		t.Fatal(err)
	}
	// The demotion holds the account's row while the saves come in.
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if _, err := tx.Exec(ctx, `UPDATE users SET role = 'user' WHERE id = $1`, user); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Queries.WithTx(tx).RevokeMessageDrafts(ctx, &user); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() {
		// The revision the demotion is about to make: a predicted one.
		_, err := s.SaveBuyRules(ctx, watch, user, payingRules(), 2)
		done <- err
	}()
	go func() {
		_, err := s.SaveBuyerAccount(ctx, user, capped(), 1)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("saved while the demotion held the account: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; !errors.Is(err, ErrBuyNotAdmin) {
			t.Fatalf("a save after the demotion: %v", err)
		}
	}
	if r, _ := buyRulesOf(t, s, watch); r.On() {
		t.Fatalf("rules after the demotion: %+v", r)
	}
	// A blocked admin can't save either.
	other := newAccount(t, s, "ander@voorbeeld.nl", "old password 123", i18n.NL)
	execSQL(t, s, `UPDATE users SET role = 'admin', blocked_at = now() WHERE id = $1`, other)
	if _, err := s.SaveBuyerAccount(ctx, other, capped(), 0); !errors.Is(err, ErrBuyNotAdmin) {
		t.Fatalf("a blocked admin: %v", err)
	}
}

// A stale revision is a 409 before the spend-cap check, both ways round.
func TestBuyRulesStaleBeforeCap(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := newWatchOf(t, s, admin)
	if _, err := s.SaveBuyerAccount(ctx, admin, capped(), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveBuyRules(ctx, watch, admin, payingRules(), 1); err != nil {
		t.Fatal(err)
	}
	// An old tab clears the cap a product uses.
	if _, err := s.SaveBuyerAccount(ctx, admin, config.DefaultBuyerAccount(), 0); !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("an old account tab: %v", err)
	}
	// An old tab turns on paying while the account has no cap.
	execSQL(t, s, `DELETE FROM buyer_accounts WHERE user_id = $1`, admin)
	if _, err := s.SaveBuyRules(ctx, watch, admin, payingRules(), 1); !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("an old product tab: %v", err)
	}
}

// A save that races an archive gets a 404 or a 409, never a write to an
// archived product.
func TestBuyRulesSaveRacesArchive(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	watch := newWatchOf(t, s, admin)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	if n, err := s.Queries.WithTx(tx).ArchiveWatch(ctx, db.ArchiveWatchParams{ID: watch, Revision: 1}); err != nil || n != 1 {
		t.Fatalf("archive: %d, %v", n, err)
	}
	done := make(chan error, 1)
	go func() {
		rules := config.DefaultBuyRules()
		rules.Mode = config.BuyModeAsk
		_, err := s.SaveBuyRules(ctx, watch, admin, rules, 1)
		done <- err
	}()
	// The save reads the product before the archive commits, then waits for
	// its row.
	select {
	case err := <-done:
		t.Fatalf("saved while the archive held the product: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrBuyRulesProduct) && !errors.Is(err, ErrBuyRulesConflict) {
		t.Fatalf("a save racing an archive: %v", err)
	}
	if r, _ := buyRulesOf(t, s, watch); r.On() {
		t.Fatalf("rules after the archive: %+v", r)
	}
}

// An account row this build can't read has no spend cap, and keeps its
// revision, so the page can still save over it.
func TestBuyerAccountUnreadable(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	execSQL(t, s, `INSERT INTO buyer_accounts (user_id, settings, revision) VALUES ($1, '{"version": 9, "spend_cap_day_cents": 100}', 3)`, admin)
	view, err := s.BuyerAccount(ctx, admin)
	if err != nil || view.Settings.HasSpendCap() || view.Revision != 3 {
		t.Fatalf("unreadable: %+v, %v", view, err)
	}
	watch := newWatchOf(t, s, admin)
	if _, err := s.SaveBuyRules(ctx, watch, admin, payingRules(), 1); !errors.Is(err, ErrBuyPayNeedsCap) {
		t.Fatalf("paying on an unreadable cap: %v", err)
	}
	if saved, err := s.SaveBuyerAccount(ctx, admin, capped(), 3); err != nil || saved.Revision != 4 || !saved.Settings.HasSpendCap() {
		t.Fatalf("saved over it: %+v, %v", saved, err)
	}
}

// The account's own details (#151) are stored apart from the settings, so a
// build before them, which reads the settings strictly, ignores them.
func TestBuyerAccountOwnDetailsApart(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	admin := testkit.Admin(t, s.DB)
	a := config.DefaultBuyerAccount()
	a.FirstName, a.Phone, a.Street, a.Postcode = "Sanne", "06 12345678", "Dam 12", "1012 JS"
	view, err := s.SaveBuyerAccount(ctx, admin, a, 0)
	if err != nil || view.Settings.Phone != "06 12345678" || view.Settings.Street != "Dam 12" || view.Settings.Postcode != "1012 JS" {
		t.Fatalf("saved %+v, %v", view, err)
	}
	var settings, own string
	if err := s.DB.QueryRow(ctx, `SELECT settings::text, own::text FROM buyer_accounts WHERE user_id = $1`, admin).Scan(&settings, &own); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(settings, "phone") || strings.Contains(settings, "Dam") || !strings.Contains(own, "Dam 12") {
		t.Fatalf("settings %s, own %s", settings, own)
	}
	if _, err := config.ReadBuyerAccount([]byte(settings)); err != nil {
		t.Fatalf("the settings no longer read as before: %v", err)
	}
	// Own details this build can't read are left out; the rest stays.
	execSQL(t, s, `UPDATE buyer_accounts SET own = '{"phone": "12"}' WHERE user_id = $1`, admin)
	if view, err := s.BuyerAccount(ctx, admin); err != nil || view.Settings.FirstName != "Sanne" || view.Settings.Phone != "" {
		t.Fatalf("read %+v, %v", view, err)
	}
}
