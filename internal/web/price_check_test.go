package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

// The web app only adds the price check; a scraper runs it, and the page
// polls for the result.
func TestPriceCheckAPIQueuesAJobForTheScrapers(t *testing.T) {
	m := testManager(t)
	h := adminHandler(t, m)
	token := apiRequest(h, "GET", "/api/watches", "", "", "").Header().Get("X-CSRF-Token")
	if got := apiRequest(h, "POST", "/api/price-check", `{"query":"Mac mini M2"}`, token, ""); got.Code != 409 {
		t.Fatalf("price check queued while no scraper runs: %d", got.Code)
	}
	execSQL(t, m.Store, `INSERT INTO scrapers (id, last_heartbeat) VALUES ('scraper-1', now())`)
	if got := apiRequest(h, "POST", "/api/price-check", `{"query":"Mac mini M2"}`, "", ""); got.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF accepted: %d", got.Code)
	}
	if got := apiRequest(h, "POST", "/api/price-check", `{"query":" "}`, token, ""); got.Code != 400 {
		t.Fatalf("invalid query: %d", got.Code)
	}
	got := apiRequest(h, "POST", "/api/price-check", `{"query":"  Mac   mini M2 ","bids":true}`, token, "")
	var job store.PriceCheck
	if got.Code != 202 || json.Unmarshal(got.Body.Bytes(), &job) != nil || job.Status != "pending" || !UUIDPattern.MatchString(job.ID) {
		t.Fatalf("start: %d %s", got.Code, got.Body.String())
	}
	if again := apiRequest(h, "POST", "/api/price-check", `{"query":"Mac mini M4"}`, token, ""); again.Code != 409 {
		t.Fatalf("second check while one waits: %d", again.Code)
	}
	poll := func() store.PriceCheck {
		t.Helper()
		w := apiRequest(h, "GET", "/api/price-check/"+job.ID, "", "", "")
		var out store.PriceCheck
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return out
	}
	if p := poll(); p.Status != "pending" || p.Result != nil {
		t.Fatalf("%+v", p)
	}
	var query string
	var bids bool
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT query, bids FROM search_jobs WHERE id = $1`, job.ID).Scan(&query, &bids); err != nil || query != "Mac mini M2" || !bids {
		t.Fatalf("query not normalised, or bids not asked for: %q %v %v", query, bids, err)
	}
	// What a scraper does when it finishes.
	execSQL(t, m.Store, `UPDATE search_jobs SET status = 'running', started_at = now() WHERE id = $1`, job.ID)
	bidListing := deals.PriceItem{Product: marktplaats.Product{ID: "m1", Title: "PS5 Slim", PriceType: "FAST_BID"}, BidState: deals.BidsWaiting,
		Extras: []deals.Extra{{Key: "deals.extra.bundle", Text: "with extras"}}}
	stored := deals.PriceCheck{Query: "Mac mini M2", BidsWaiting: true, Groups: []deals.PriceGroup{{Label: "Mac mini M2", Items: []deals.PriceItem{},
		Ranges: []deals.PriceRange{{Kind: "good_deal", Label: "Good deal", Low: 9000, High: 10800}}},
		{Label: "Version unknown", LabelKey: "pricecheck.group.unknown", Items: []deals.PriceItem{}, Unpriced: []deals.PriceItem{bidListing}}}}
	if err := m.Store.FinishPriceCheck(context.Background(), job.ID, stored, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	done := poll()
	var result deals.PriceCheck
	if done.Status != "done" || json.Unmarshal(done.Result, &result) != nil || result.Query != "Mac mini M2" || !result.BidsWaiting {
		t.Fatalf("%+v %s", done, done.Result)
	}
	// The ranges, labels and tags are read in the request's language: Dutch by default.
	if r := result.Groups[0].Ranges[0]; r.Kind != "good_deal" || r.Label != "Goede deal" || r.High != 10800 || !strings.HasPrefix(r.Explanation, "75–90% van de mediaan.") {
		t.Fatalf("%+v", r)
	}
	if g := result.Groups[1]; g.Label != "Versie onbekend" || g.Unpriced[0].Extras[0].Text != "met extra's" || g.Unpriced[0].BidState != deals.BidsWaiting {
		t.Fatalf("%+v", g)
	}
	// A scraper that stopped halfway leaves the check waiting; after
	// store.BidsGiveUp readers stop waiting.
	execSQL(t, m.Store, `UPDATE search_jobs SET finished_at = now() - interval '10 minutes' WHERE id = $1`, job.ID)
	if json.Unmarshal(poll().Result, &result) != nil || result.BidsWaiting || result.Groups[1].Unpriced[0].BidState != deals.BidsUnread {
		t.Fatalf("still waiting: %+v", result)
	}
	execSQL(t, m.Store, `UPDATE search_jobs SET finished_at = now() WHERE id = $1`, job.ID)
	// The scraper stores the bids it read; the next poll shows them.
	stored.Groups[1].Unpriced[0].SetBids([]marktplaats.Bid{{Cents: 40000, At: time.Now()}})
	stored.BidsWaiting = false
	if err := m.Store.UpdatePriceCheck(context.Background(), job.ID, stored); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(poll().Result, &result) != nil || result.BidsWaiting || result.Groups[1].Unpriced[0].Bids[0].Cents != 40000 {
		t.Fatalf("%+v", result)
	}
	english := httptest.NewRequest("GET", "http://localhost/api/price-check/"+job.ID, nil)
	english.Header.Set("Accept-Language", "en-GB,en;q=0.9")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, english)
	if json.Unmarshal(w.Body.Bytes(), &done) != nil || json.Unmarshal(done.Result, &result) != nil || result.Groups[0].Ranges[0].Label != "Good deal" ||
		result.Groups[0].Ranges[0].Explanation != "75–90% of the median. A discounted offer with room to negotiate." {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/price-check/" + upperUUID(job.ID), "/api/price-check/0192f3a4-0000-7000-8000-000000000001"} {
		if w := apiRequest(h, "GET", path, "", "", ""); w.Code != 404 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	execSQL(t, m.Store, `UPDATE scrapers SET blocked_reason = 'HTTP 403'`)
	if got := apiRequest(h, "POST", "/api/price-check", `{"query":"Mac mini M2"}`, token, ""); got.Code != 409 {
		t.Fatalf("price check queued while every scraper is stopped: %d", got.Code)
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
