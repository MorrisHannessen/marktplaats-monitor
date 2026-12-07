package web

import (
	"encoding/json"
	"testing"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/store"
)

func TestBuyRulesRoutes(t *testing.T) {
	h, m, admin, cookie, user := adminApp(t)
	ctx := t.Context()
	watch, err := m.Store.CreateWatch(ctx, m.Store.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := m.Store.CreateWatch(ctx, m.Store.Queries, manualTestConfig(), user)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := m.Store.CreateWatch(ctx, m.Store.Queries, manualTestConfig(), admin)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE watches SET archived_at = now() WHERE id = $1`, archived)
	path := "/api/watches/" + watch + "/buy-rules"
	w, _ := as(h, cookie, "GET", path, "")
	var view store.BuyRulesView
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil || view.Rules.On() || view.Revision != 1 || view.Defaults != config.DefaultBuyRules() {
		t.Fatalf("read: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "PUT", path, `{"revision": 1, "rules": {"mode": "auto", "price": {"max_cents": 25000}, "pickup": {"allowed": true, "max_km": 15}}}`)
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil || view.Rules.Mode != "auto" || view.Rules.Pickup.MaxKm != 15 || view.Revision != 2 {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	for _, c := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"PUT", path, `{"revision": 1, "rules": {}}`, 409, "buy.conflict"},
		{"PUT", path, `{"revision": 2, "rules": {"mode": "auto"}}`, 400, "buy.auto_needs_max"},
		{"PUT", path, `{"revision": 2, "rules": {"tone": "kort\u0000"}}`, 400, "buy.text"},
		{"PUT", path, `{"revision": 2, "rules": {"extra": true}}`, 400, "buy.invalid"},
		{"PUT", path, `{"revision": 2, "rules": {"shipping": {"allowed": true}, "pay_without_yes": true}}`, 400, "buy.pay_needs_cap"},
		{"GET", "/api/watches/" + theirs + "/buy-rules", "", 404, "watch.not_found"},
		{"PUT", "/api/watches/" + theirs + "/buy-rules", `{"revision": 1, "rules": {}}`, 404, "watch.not_found"},
		{"GET", "/api/watches/not-an-id/buy-rules", "", 404, "watch.not_found"},
		{"PUT", "/api/watches/" + theirs + "/buy-rules", `{"revision": 1, "rules": {"shipping": {"allowed": true}, "pay_without_yes": true}}`, 404, "watch.not_found"},
		{"GET", "/api/watches/" + archived + "/buy-rules", "", 404, "watch.not_found"},
		{"PUT", "/api/watches/" + archived + "/buy-rules", `{"revision": 1, "rules": {}}`, 404, "watch.not_found"},
		{"PUT", path, `{"revision": 2, "rules": {"MODE": "off"}}`, 400, "buy.invalid"},
		{"PUT", "/api/account/buyer", `{"revision": 0, "settings": {"first_name": "Sa\u0000nne"}}`, 400, "buy.text"},
		{"PUT", "/api/account/buyer", `{"revision": 0, "settings": {"spend_cap_day_cents": 0}}`, 400, "buy.spend_cap"},
		{"PUT", "/api/account/buyer", `{"revision": 4, "settings": {}}`, 409, "buy.conflict"},
	} {
		if w, _ := as(h, cookie, c.method, c.path, c.body); w.Code != c.status || codeOf(w) != c.code {
			t.Errorf("%s %s %s: %d %s, want %d %s", c.method, c.path, c.body, w.Code, w.Body, c.status, c.code)
		}
	}
	w, _ = as(h, cookie, "GET", "/api/account/buyer", "")
	var account store.BuyerAccountView
	if err := json.Unmarshal(w.Body.Bytes(), &account); w.Code != 200 || err != nil || account.Revision != 0 || account.Settings.HasSpendCap() {
		t.Fatalf("account: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "PUT", "/api/account/buyer", `{"revision": 0, "settings": {"first_name": "Sanne", "spend_cap_day_cents": 20000, "pickup_times": [{"day": "sat", "from": "10:00", "to": "12:00"}]}}`)
	if err := json.Unmarshal(w.Body.Bytes(), &account); w.Code != 200 || err != nil || account.Revision != 1 || account.Settings.FirstName != "Sanne" || len(account.Settings.PickupTimes) != 1 {
		t.Fatalf("account save: %d %s", w.Code, w.Body)
	}
	// With a cap, paying without a yes can be switched on.
	w, _ = as(h, cookie, "PUT", path, `{"revision": 2, "rules": {"shipping": {"allowed": true}, "pay_without_yes": true}}`)
	if w.Code != 200 {
		t.Fatalf("paying with a cap: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "PUT", "/api/account/buyer", `{"revision": 1, "settings": {}}`)
	if w.Code != 400 || codeOf(w) != "buy.cap_in_use" {
		t.Fatalf("clearing the cap in use: %d %s", w.Code, w.Body)
	}
}
