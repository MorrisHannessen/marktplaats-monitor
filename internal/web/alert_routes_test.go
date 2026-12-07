package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
)

func TestSetAlertsAndGetUpdatesOverMCP(t *testing.T) {
	srv, h, _, _, cookie := agentApp(t)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	out := mustTool[map[string]any](t, agent, "set_alerts", map[string]any{"email": true})
	if out["email"] != true || out["telegram"] != false || out["message"] != "Je krijgt nieuwe deals nu per e-mail, hooguit eens per tien minuten." {
		t.Fatalf("set_alerts: %v", out)
	}
	if w, _ := as(h, cookie, "GET", "/api/account/alerts", ""); !strings.Contains(w.Body.String(), `"email":true`) {
		t.Fatalf("alerts: %s", w.Body)
	}
	mustTool[map[string]any](t, agent, "track_product", map[string]any{"description": "PS5 Slim onder 300"})
	first := mustTool[map[string]any](t, agent, "get_updates", nil)
	since, err := time.Parse(time.RFC3339, first["since"].(string))
	if err != nil || time.Since(since) < 23*time.Hour || first["new_total"] != float64(0) || len(first["products"].([]any)) != 1 {
		t.Fatalf("first get_updates: %v %v", first, err)
	}
	// The next one starts where this one ended, two minutes earlier.
	second := mustTool[map[string]any](t, agent, "get_updates", nil)
	until, _ := time.Parse(time.RFC3339, first["until"].(string))
	// The cursor is stored in microseconds.
	if got, _ := time.Parse(time.RFC3339, second["since"].(string)); !got.Equal(until.Add(-updatesOverlap).Truncate(time.Microsecond)) {
		t.Fatalf("second since %v, first until %v", second["since"], first["until"])
	}
	if text, failed := callTool(t, agent, "get_updates", map[string]any{"since": "yesterday"}); !failed || !strings.Contains(text, "2026-11-16T08:00:00Z") {
		t.Fatalf("bad since: %v %s", failed, text)
	}
	out = mustTool[map[string]any](t, agent, "set_alerts", map[string]any{"email": false})
	if out["email"] != false || !strings.Contains(out["message"].(string), "geen meldingen") {
		t.Fatalf("off: %v", out)
	}
}

func TestGetUpdatesReadsEveryListingOldestFirst(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	tracked := mustTool[map[string]any](t, agent, "track_product", map[string]any{"description": "PS5 Slim onder 300"})
	id := tracked["tracking"].(map[string]any)["id"].(string)
	// A manual product, so every listing counts as a deal.
	product, err := monitor.NewFleet(m).Owned(id, user)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := product.View()
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings.Config
	cfg.Search.Discovery = "manual"
	if settings, err = product.Update(cfg, settings.Revision); err != nil {
		t.Fatal(err)
	}
	cfg = settings.Config
	watch := product.Store
	// More listings than one page of the deal list.
	found := []marktplaats.Product{}
	for i := range 35 {
		p := sample(fmt.Sprintf("m%02d", i), int64(20000+i*100))
		p.Title = "PS5 Slim disc console"
		p.Description = fmt.Sprintf("Werkt prima, %d keer gebruikt, ophalen in Utrecht.", i+2)
		found = append(found, p)
	}
	mustRecord(t, watch, found, cfg, time.Now().Add(-10*time.Minute))
	first := mustTool[map[string]any](t, agent, "get_updates", nil)
	if first["new_total"] != float64(35) {
		t.Fatalf("first: %v", first["new_total"])
	}
	// Nothing new since: the listings of ten minutes ago don't come again.
	if second := mustTool[map[string]any](t, agent, "get_updates", nil); second["new_total"] != float64(0) {
		t.Fatalf("second: %v", second["new_total"])
	}
	newer := sample("m900", 21000)
	newer.Title = "PS5 Slim digital console"
	newer.Description = "Nieuw in doos, bon erbij."
	mustRecord(t, watch, append(found, newer), cfg, time.Now())
	third := mustTool[map[string]any](t, agent, "get_updates", nil)
	listings := third["products"].([]any)[0].(map[string]any)["new_listings"].([]any)
	if third["new_total"] != float64(1) || listings[0].(map[string]any)["listing_id"] != "m900" {
		t.Fatalf("third: %v", third)
	}
	// A look back with since leaves the cursor alone.
	back := mustTool[map[string]any](t, agent, "get_updates", map[string]any{"since": time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)})
	listings = back["products"].([]any)[0].(map[string]any)["new_listings"].([]any)
	if back["new_total"] != float64(36) || back["more"] != false || listings[len(listings)-1].(map[string]any)["listing_id"] != "m900" {
		t.Fatalf("since: %v", back["new_total"])
	}
	if next := mustTool[map[string]any](t, agent, "get_updates", nil); next["new_total"] != float64(1) {
		t.Fatalf("after since, the cursor moved: %v", next["new_total"])
	}
}

// get_updates returns at most updatesMax listings a call, whole batches, and
// the next call, from the cursor or with since = until, goes on where it
// stopped (#111).
func TestGetUpdatesPages(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	tracked := mustTool[map[string]any](t, agent, "track_product", map[string]any{"description": "PS5 Slim onder 300"})
	id := tracked["tracking"].(map[string]any)["id"].(string)
	product, err := monitor.NewFleet(m).Owned(id, user)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := product.View()
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings.Config
	cfg.Search.Discovery = "manual"
	if settings, err = product.Update(cfg, settings.Revision); err != nil {
		t.Fatal(err)
	}
	cfg = settings.Config
	// Three batches of 100, each found at one moment.
	found := []marktplaats.Product{}
	for batch := range 3 {
		for i := range 100 {
			p := sample(fmt.Sprintf("m%d%02d", batch, i), int64(20000+i*10))
			p.Title = "PS5 Slim disc console"
			p.Description = fmt.Sprintf("Werkt prima, batch %d, nummer %d, ophalen in Utrecht.", batch, i)
			found = append(found, p)
		}
		mustRecord(t, product.Store, found, cfg, time.Now().Add(time.Duration(batch-3)*20*time.Minute))
	}
	total := func(out map[string]any) int { return int(out["new_total"].(float64)) }
	// With since = until.
	first := mustTool[map[string]any](t, agent, "get_updates", map[string]any{"since": time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)})
	if total(first) != 200 || first["more"] != true {
		t.Fatalf("first page: %d, more %v; want 200, true", total(first), first["more"])
	}
	second := mustTool[map[string]any](t, agent, "get_updates", map[string]any{"since": first["until"]})
	listings := second["products"].([]any)[0].(map[string]any)["new_listings"].([]any)
	if total(second) != 100 || second["more"] != false || !strings.HasPrefix(listings[0].(map[string]any)["listing_id"].(string), "m2") {
		t.Fatalf("second page: %d, more %v; want the last batch", total(second), second["more"])
	}
	// From the cursor.
	if out := mustTool[map[string]any](t, agent, "get_updates", nil); total(out) != 200 || out["more"] != true {
		t.Fatalf("cursor, first: %d %v", total(out), out["more"])
	}
	if out := mustTool[map[string]any](t, agent, "get_updates", nil); total(out) != 100 || out["more"] != false {
		t.Fatalf("cursor, second: %d %v", total(out), out["more"])
	}
	if out := mustTool[map[string]any](t, agent, "get_updates", nil); total(out) != 0 {
		t.Fatalf("cursor, third: %d", total(out))
	}
	// Further back than the list goes is refused.
	if text, isErr := callTool(t, agent, "get_updates", map[string]any{"since": time.Now().Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)}); !isErr || !strings.Contains(text, "7 dagen") {
		t.Fatalf("since 8 days ago: %q %v", text, isErr)
	}
}
