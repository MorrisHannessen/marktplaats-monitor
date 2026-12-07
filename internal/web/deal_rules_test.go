package web

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// The Dealregels page: the rules that hold, a trial of changed rules on what a
// product already saw, and a save that every product then follows.
func TestDealRulesPage(t *testing.T) {
	h, m, _, cookie, user := adminApp(t)
	cfg := dealConfig()
	cfg.Monitor.Enabled = true
	id, err := m.Store.CreateWatch(t.Context(), m.Store.Queries, cfg, user)
	if err != nil {
		t.Fatal(err)
	}
	watch := m.Store.ForWatch(id)
	listings := []marktplaats.Product{}
	for i, price := range []int64{32000, 40000, 40000, 41000, 42000, 43000} {
		listings = append(listings, dealProduct(fmt.Sprintf("m%d", i), price))
	}
	bid := dealProduct("m99", 24000)
	bid.PriceType = "MIN_BID"
	listings = append(listings, bid)
	mustRecord(t, watch, listings, cfg, time.Now())

	w, _ := as(h, cookie, "GET", "/api/admin/deal-rules", "")
	var page store.DealRulesView
	if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
		t.Fatalf("%d %s (%v)", w.Code, w.Body, err)
	}
	if page.Version != "" || page.Rules.GoodDealPercent != 15 || len(page.History) != 0 || len(page.Accessories) == 0 || len(page.Products) == 0 || page.Products[0].ID != id || page.Products[0].Listings != 7 {
		t.Fatalf("page: %s", w.Body)
	}

	w, _ = as(h, cookie, "POST", "/api/admin/deal-rules/try", `{"product":"`+id+`","rules":{"bid_from":true}}`)
	var trial store.DealRulesTrial
	if err := json.Unmarshal(w.Body.Bytes(), &trial); w.Code != 200 || err != nil {
		t.Fatalf("%d %s (%v)", w.Code, w.Body, err)
	}
	if trial.Product != id || trial.Before.Seen != 7 || trial.After.Deals != trial.Before.Deals+1 || len(trial.Changes.New) != 1 || trial.Changes.New[0].ID != "m99" || len(trial.Products) != 1 {
		t.Fatalf("trial: %s", w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/admin/deal-rules/try", `{"product":"0192f3a4-0000-7000-8000-000000000009","rules":{}}`); w.Code != 404 {
		t.Fatalf("unknown product: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"version":"","rules":{"good_deal_percent":0}}`, `{"version":"","rules":{"damage":["<b>"]}}`, `{"version":"","rules":[]}`} {
		if w, _ := as(h, cookie, "PUT", "/api/admin/deal-rules", body); w.Code != 400 {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}

	w, _ = as(h, cookie, "PUT", "/api/admin/deal-rules", `{"version":"","rules":{"bid_from":true}}`)
	if err := json.Unmarshal(w.Body.Bytes(), &page); w.Code != 200 || err != nil {
		t.Fatalf("%d %s (%v)", w.Code, w.Body, err)
	}
	if page.Version == "" || !page.Rules.BidFrom || len(page.History) != 1 || page.History[0].Email != "beheer@voorbeeld.nl" {
		t.Fatalf("saved: %s", w.Body)
	}
	// A page that loaded before this save can't overwrite it unseen.
	if w, _ := as(h, cookie, "PUT", "/api/admin/deal-rules", `{"version":"","rules":{}}`); w.Code != 409 || codeOf(w) != "rules.conflict" {
		t.Fatalf("stale save: %d %s", w.Code, w.Body)
	}
	saved, _, err := watch.LoadSettings(cfg)
	if err != nil || !saved.DealRules().BidFrom {
		t.Fatalf("the product doesn't follow the saved rules: %v", err)
	}
	view, err := watch.Deals(t.Context(), saved, time.Now(), "all", 0, 30, i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range view.Items {
		found = found || d.Product.ID == "m99" && d.Bid == nil && d.AtTarget
	}
	if !found || view.Rules.GoodDealPercent != 15 {
		t.Fatalf("the bid from €240 is no deal under the saved rules: %+v", view.Items)
	}
}
