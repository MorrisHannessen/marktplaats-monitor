package store

import (
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
)

func TestIDsPersistAndBaselineIsQuiet(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	now := time.Now()
	r := mustRecord(t, s, []marktplaats.Product{sample("m1", 25000)}, c, now)
	if r.New != 1 || r.Queued != 0 || !r.Baseline {
		t.Fatalf("first run: %+v", r)
	}
	r = mustRecord(t, s, []marktplaats.Product{sample("m1", 24900), sample("m2", 20000)}, c, now.Add(time.Minute))
	if r.New != 1 || r.Queued != 1 || r.Baseline {
		t.Fatalf("repeat: %+v", r)
	}
	st, _ := s.Status()
	if st.Products != 2 || st.PendingAlerts != 1 {
		t.Fatal(st)
	}
	products, _ := s.Products(10, 0)
	for _, p := range products {
		if p.ID == "m1" && *p.PriceCents != 24900 {
			t.Error("latest price not updated")
		}
	}
}
func TestPriceDropsAccumulateFromAlertAnchor(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	c.Notifications.NotifyOnPriceDrop = true
	c.Notifications.MinPriceDrop = 500
	now := time.Now()
	mustRecord(t, s, []marktplaats.Product{sample("m1", 25000)}, c, now)
	if r := mustRecord(t, s, []marktplaats.Product{sample("m1", 24800)}, c, now); r.Queued != 0 {
		t.Fatal(r)
	}
	if r := mustRecord(t, s, []marktplaats.Product{sample("m1", 24500)}, c, now); r.Queued != 1 {
		t.Fatal(r)
	}
	if r := mustRecord(t, s, []marktplaats.Product{sample("m1", 24500)}, c, now); r.Queued != 0 {
		t.Fatal("same drop queued twice")
	}
}
func TestKnownIDDoesNotQueuePriceAlertsByDefault(t *testing.T) {
	s := testStore(t)
	c := manualTestConfig()
	c.Notifications.Enabled = true
	now := time.Now()
	mustRecord(t, s, []marktplaats.Product{sample("m1", 25000)}, c, now)
	if r := mustRecord(t, s, []marktplaats.Product{sample("m1", 10000)}, c, now); r.Queued != 0 {
		t.Fatal(r)
	}
}
