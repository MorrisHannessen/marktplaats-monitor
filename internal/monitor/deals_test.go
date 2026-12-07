package monitor

import (
	"context"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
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
func mustDeals(t *testing.T, s *store.Store, cfg config.Config, now time.Time, filter string) store.DealsView {
	t.Helper()
	d, err := s.Deals(context.Background(), cfg, now, filter, 0, 100, i18n.EN)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDealAlertsRejectAccessoriesAndSendCheapestFirst(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	bad := dealProduct("m1", 5000)
	bad.Title = "PS5 controller met kabel"
	r := mustRecord(t, s, []marktplaats.Product{dealProduct("m2", 24000), bad, dealProduct("m9", 20000)}, c, now)
	if r.Queued != 2 {
		t.Fatal(r)
	}
	n := &fakeNotifier{}
	if err := flush(s, c, n, now); err != nil {
		t.Fatal(err)
	}
	// In the account's language: Dutch.
	if n.Calls != 2 || !strings.Contains(n.Messages[0], "<b>€200</b> vraagprijs") || !strings.Contains(n.Messages[0], "Op of onder je €250 · ") || !strings.Contains(n.Messages[0], "Model: PS5 Slim · Disc · 1 TB\n") ||
		!strings.Contains(n.Messages[0], "Alleen de vraagprijs: verzending, kosten en staat zijn niet gecheckt.") {
		t.Fatal(n.Messages)
	}
}

func TestDealAlertRechecksChangedCondition(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	p := dealProduct("m1", 22000)
	mustRecord(t, s, []marktplaats.Product{p}, c, now)
	p.Description = "Console is defect"
	mustRecord(t, s, []marktplaats.Product{p}, c, now.Add(time.Second))
	n := &fakeNotifier{}
	if err := flush(s, c, n, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n.Calls != 0 {
		t.Fatal("damaged listing alerted")
	}
}

func TestWrongProductsDoNotSaveCompareOrAlert(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled, c.Monitor.NotifyExisting = true, true
	products := []marktplaats.Product{dealProduct("m1", 22000)}
	for _, id := range []string{"m2", "m3", "m4", "m5", "m6", "m7"} {
		p := dealProduct(id, 40000)
		p.Title = "PS5 Slim Disc 1TB Mystery Adventure"
		products = append(products, p)
	}
	if result := mustRecord(t, s, products, c, now); result.Queued != 1 {
		t.Fatal(result)
	}
	view := mustDeals(t, s, c, now, "saved")
	if view.Total != 1 || view.Items[0].ComparableN != 0 || view.Items[0].MedianCents != nil {
		t.Fatal("non-hardware listings polluted the shortlist/comparisons", view)
	}
	// An existing queued alert must also obey the new product check at delivery.
	products[0].Title = "Horizon Forbidden West PS5"
	mustRecord(t, s, products[:1], c, now.Add(time.Second))
	n := &fakeNotifier{}
	if err := flush(s, c, n, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n.Calls != 0 {
		t.Fatal("wrong product sent to Telegram", strings.Join(n.Messages, "\n"))
	}
}
