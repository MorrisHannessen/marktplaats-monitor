package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

func dealConfig() config.Config {
	c := config.DefaultConfig()
	c.Notifications.MaxPrice = ptr(marktplaats.Money(25000))
	return c
}
func dealProduct(id string, price int64) marktplaats.Product {
	p := sample(id, price)
	p.Title = "PS5 Slim Disc 1TB"
	return p
}

func TestDealsAPIReadOnlyAndValidated(t *testing.T) {
	m := testManager(t)
	c := dealConfig()
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000)}, c, time.Now())
	h := adminHandler(t, m)
	deals := "/api/watches/" + m.Store.WatchID + "/deals"
	for _, path := range []string{deals, deals + "?view=all", deals + "?view=review", deals + "?view=overview"} {
		w := apiRequest(h, "GET", path, "", "", "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var view store.DealsView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"?offset=-1", "?offset=no", "?offset=5001", "?view=wrong"} {
		if w := apiRequest(h, "GET", deals+query, "", "", ""); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	if w := apiRequest(h, "GET", "/api/watches/missing/deals", "", "", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

// Opt-in browser fixture. Never reads the real database or contacts a source.
// Run only in an isolated container, with a short go test timeout.
func TestDealBrowserPreview(t *testing.T) {
	if os.Getenv("DEAL_BROWSER_PREVIEW") != "1" {
		t.Skip("isolated browser fixture only")
	}
	s, c, now := testStore(t), dealConfig(), time.Now()
	products := []marktplaats.Product{}
	for i, price := range []int64{32000, 39000, 40000, 40000, 41000, 42000} {
		products = append(products, dealProduct(fmt.Sprintf("m%d", i+100), price))
	}
	p := dealProduct("m200", 24500)
	p.Title = "PS5 Slim Disc 1TB + 2 controllers + 3 games"
	products = append(products, p)
	p = dealProduct("m201", 19500)
	p.Title = "PS5 Digital"
	products = append(products, p)
	p = dealProduct("m202", 6000)
	p.Title = "PS5 controller met kabel"
	products = append(products, p)
	p = dealProduct("m203", 15000)
	p.Description = "Console is defect"
	products = append(products, p)
	p = dealProduct("m204", 100)
	products = append(products, p)
	mustRecord(t, s, products, c, now)
	m, err := monitor.NewManager(s)
	if err != nil {
		t.Fatal(err)
	}
	t.Log("Isolated sample-listing UI listening on :8080; monitoring never runs")
	preview := http.NewServeMux()
	app := adminHandler(t, m)
	preview.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Same-origin framing for a genuine 390px viewport check.
		result := httptest.NewRecorder()
		app.ServeHTTP(result, r)
		for name, values := range result.Header() {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Content-Security-Policy", strings.ReplaceAll(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'", "frame-ancestors 'self'"))
		w.WriteHeader(result.Code)
		_, _ = w.Write(result.Body.Bytes())
	})
	preview.HandleFunc("GET /__preview/mobile", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html lang="en"><head><title>Isolated mobile QA</title><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="margin:0;background:#eee"><iframe title="390px app preview" src="/" style="border:0;width:390px;height:1500px;background:white"></iframe></body></html>`)
	})
	if err := http.ListenAndServe(":8080", preview); err != nil {
		t.Fatal(err)
	}
}

// An account assesses at most assessesPerMinute deal lists a minute (#111).
func TestDealsAPILimitsAssessmentsPerAccount(t *testing.T) {
	m := testManager(t)
	c := dealConfig()
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000)}, c, time.Now())
	h := adminHandler(t, m)
	deals := "/api/watches/" + m.Store.WatchID + "/deals"
	for i := range assessesPerMinute {
		if w := apiRequest(h, "GET", deals, "", "", ""); w.Code != 200 {
			t.Fatalf("read %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := apiRequest(h, "GET", deals, "", "", ""); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("past the limit: %d %q, want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
}

// With the cache (as in cmd/web), a list it holds is read without counting
// in the account's limit, and a new check makes a new list at once (#111).
func TestDealsAPIFromTheCache(t *testing.T) {
	m := testManager(t)
	m.Store.CacheDeals()
	c := dealConfig()
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000)}, c, time.Now())
	h := adminHandler(t, m)
	deals := "/api/watches/" + m.Store.WatchID + "/deals?view=all"
	read := func() store.DealsView {
		t.Helper()
		w := apiRequest(h, "GET", deals, "", "", "")
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var view store.DealsView
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	for range assessesPerMinute + 10 {
		read()
	}
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000), dealProduct("m2", 19000)}, c, time.Now())
	if view := read(); view.Total != 2 {
		t.Fatalf("after a new check: %d deals, want 2", view.Total)
	}
}

// An account reads at most historiesPerMinute price histories a minute (#111).
func TestHistoryAPILimitsPerAccount(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	history := "/api/watches/" + m.Store.WatchID + "/history"
	for i := range historiesPerMinute {
		if w := apiRequest(h, "GET", history, "", "", ""); w.Code != 200 {
			t.Fatalf("read %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := apiRequest(h, "GET", history, "", "", ""); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("past the limit: %d %q, want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
}
