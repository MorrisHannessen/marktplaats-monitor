package web

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

func TestHistoryAPI(t *testing.T) {
	m := testManager(t)
	c := dealConfig()
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	found := now.Add(-48 * time.Hour)
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000)}, c, found)
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 19000)}, c, now)
	amsterdam, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().In(amsterdam).Format(time.DateOnly)
	h := adminHandler(t, m)
	path := "/api/watches/" + m.Store.WatchID + "/history"
	for query, days := range map[string]int{"": 30, "?days=30": 30, "?days=90": 90} {
		w := apiRequest(h, "GET", path+query, "", "", "")
		if w.Code != 200 {
			t.Fatal(query, w.Code, w.Body.String())
		}
		// The field names the app reads.
		var top map[string]json.RawMessage
		var shape struct {
			Days   []map[string]any `json:"days"`
			Events []map[string]any `json:"events"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &top); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &shape); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(top)); !slices.Equal(got, []string{"days", "events", "lowest", "now_cents"}) {
			t.Fatalf("%s: fields %v", query, got)
		}
		if len(shape.Days) != days || !reflect.DeepEqual(slices.Sorted(maps.Keys(shape.Days[0])), []string{"day", "lowest_cents"}) || shape.Days[days-1]["day"] != today {
			t.Fatalf("%s: %d days, first %v, last %v; want %d ending %s", query, len(shape.Days), shape.Days[0], shape.Days[len(shape.Days)-1], days, today)
		}
		if len(shape.Events) == 0 || !reflect.DeepEqual(slices.Sorted(maps.Keys(shape.Events[0])), []string{"at_ms", "city", "item_id", "kind", "previous_cents", "price_cents", "title"}) {
			t.Fatalf("%s: events %v", query, shape.Events)
		}
		var history deals.History
		if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil {
			t.Fatal(err)
		}
		if history.NowCents == nil || *history.NowCents != 19000 || history.Lowest == nil || *history.Lowest != (deals.HistoryLowest{Cents: 19000, Day: today}) {
			t.Fatalf("%s: now %v, lowest %+v; want 19000 today", query, history.NowCents, history.Lowest)
		}
		if two := found.In(amsterdam).Format(time.DateOnly); centsOn(history, two) != 20000 {
			t.Errorf("%s: %s at %d, want 20000", query, two, centsOn(history, two))
		}
		drop, first := history.Events[0], history.Events[len(history.Events)-1]
		if len(history.Events) != 2 || drop.Kind != "price_drop" || drop.PriceCents != 19000 || drop.PreviousCents == nil || *drop.PreviousCents != 20000 || drop.ItemID != "m1" || drop.Title != "PS5 Slim Disc 1TB" || drop.City != "Utrecht" ||
			first.Kind != "found" || first.AtMS != found.UnixMilli() || first.PriceCents != 20000 || first.PreviousCents != nil {
			t.Fatalf("%s: events %+v", query, history.Events)
		}
	}
	for _, query := range []string{"?days=7", "?days=no", "?days=-30", "?days=365"} {
		if w := apiRequest(h, "GET", path+query, "", "", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "30") {
			t.Fatal(query, w.Code, w.Body.String())
		}
	}
	if w := apiRequest(h, "GET", "/api/watches/missing/history", "", "", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	// Another account's product doesn't exist for them, whatever they ask.
	call, _ := accountCaller(t, m, "bob@example.com", i18n.EN)
	for _, query := range []string{"", "?days=7"} {
		if w := call("GET", path+query, ""); w.Code != 404 {
			t.Fatal("another account's history", query, w.Code)
		}
	}
}

// centsOn is the lowest price of day, -1 for none.
func centsOn(h deals.History, day string) int64 {
	for _, d := range h.Days {
		if d.Day == day && d.LowestCents != nil {
			return *d.LowestCents
		}
	}
	return -1
}

// The week line: the account's changes of the last seven days, across its
// products, newest first, with the product each belongs to.
func TestWeekAPI(t *testing.T) {
	m := testManager(t)
	c := dealConfig()
	if _, err := m.Update(c, mustView(t, m).Revision); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	found := now.Add(-48 * time.Hour)
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 20000)}, c, found)
	mustRecord(t, m.Store, []marktplaats.Product{dealProduct("m1", 19000)}, c, now)
	h := adminHandler(t, m)
	w := apiRequest(h, "GET", "/api/week", "", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(top)); !slices.Equal(got, []string{"days", "events", "found", "price_drops", "scam_hidden"}) {
		t.Fatalf("fields %v", got)
	}
	var week struct {
		Days       int              `json:"days"`
		Found      int              `json:"found"`
		PriceDrops int              `json:"price_drops"`
		ScamHidden int              `json:"scam_hidden"`
		Events     []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &week); err != nil {
		t.Fatal(err)
	}
	if week.Days != 7 || week.Found != 1 || week.PriceDrops != 1 || week.ScamHidden != 0 || len(week.Events) != 2 {
		t.Fatalf("week %+v", week)
	}
	if drop := week.Events[0]; drop["kind"] != "price_drop" || drop["watch_id"] != m.Store.WatchID || drop["query"] != c.Search.Query || drop["item_id"] != "m1" {
		t.Fatalf("newest event %v", drop)
	}
	// Another account sees nothing of it.
	call, _ := accountCaller(t, m, "bob@example.com", i18n.EN)
	if w := call("GET", "/api/week", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"found":0`) || !strings.Contains(w.Body.String(), `"events":[]`) {
		t.Fatal("another account's week", w.Code, w.Body.String())
	}
}
