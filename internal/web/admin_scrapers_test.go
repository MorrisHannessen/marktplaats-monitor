package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// The admin's scrapers page lists the scrapers and every account's searches,
// with the reason a scraper stopped in the reader's language.
func TestAdminScrapersPage(t *testing.T) {
	h, m, _, cookie, user := adminApp(t)
	open := func(id string) *store.Store {
		t.Helper()
		scraper, err := store.OpenStore(t.Context(), m.Store.DB, m.Store.Mongo, id, m.Store.Keys)
		if err != nil {
			t.Fatal(err)
		}
		return scraper
	}
	first, second := open("scraper-1"), open("scraper-2")
	// Through proxies of their own, so the first one's stop stays its own.
	execSQL(t, m.Store, `UPDATE scrapers SET egress = 'http://' || id`)
	if err := first.Failure(store.NoteOf(i18n.E("scraper.price_check_failed")), true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Search.Discovery, cfg.Search.Query, cfg.Monitor.Enabled = "manual", "racefiets", true
	if _, err := m.Store.CreateWatch(t.Context(), m.Store.Queries, cfg, user); err != nil {
		t.Fatal(err)
	}
	var watches int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM watches WHERE archived_at IS NULL AND enabled`).Scan(&watches); err != nil {
		t.Fatal(err)
	}

	w, _ := as(h, cookie, "GET", "/api/admin/scrapers", "")
	var view store.AdminScrapersView
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil {
		t.Fatalf("%d %s (%v)", w.Code, w.Body, err)
	}
	if view.Working != 0 || view.Products != watches || view.Capacity != 2*store.WatchesPerScraper || view.CheckSeconds != 0 || len(view.Scrapers) != 2 {
		t.Fatalf("figures: %s", w.Body)
	}
	stopped, standIn := view.Scrapers[0], view.Scrapers[1]
	if stopped.ID != first.ScraperID || stopped.State != store.ScraperStopped || stopped.Reason == "" || strings.Contains(stopped.Reason, "i18n:") {
		t.Errorf("stopped scraper: %+v", stopped)
	}
	// The stopped one keeps its place until it is resumed, so the second
	// still stands by.
	if stopped.Products != min(watches, store.WatchesPerScraper) || standIn.ID != second.ScraperID || standIn.State != store.ScraperStandby || standIn.Products != 0 {
		t.Errorf("places: %+v, %+v", stopped, standIn)
	}
	found := false
	for _, search := range view.Searches {
		found = found || search.Query == "racefiets" && search.Email == "ik@voorbeeld.nl" && search.State == store.SearchDue
	}
	if !found {
		t.Errorf("the normal account's search is missing: %s", w.Body)
	}
}
