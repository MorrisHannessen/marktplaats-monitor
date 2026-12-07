package store

import (
	"context"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
)

func TestSellerDraftsIndependentQuietAndDeduplicated(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	cfg.Messaging = config.DefaultMessaging()
	cfg.Messaging.Mode = "drafts"
	cfg.Monitor.NotifyExisting = true
	now := time.Now()
	mustRecord(t, s, []marktplaats.Product{sample("m1", 20000)}, cfg, now)
	items, err := s.SellerMessages(context.Background(), "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("baseline created drafts: %v %v", items, err)
	}
	mustRecord(t, s, []marktplaats.Product{sample("m1", 19000), sample("m2", 20000)}, cfg, now.Add(time.Second))
	items, err = s.SellerMessages(context.Background(), "", "")
	if err != nil || len(items) != 1 || items[0].ItemID != "m2" {
		t.Fatalf("new item without Telegram: %v %v", items, err)
	}
	other := newWatch(t, s, cfg)
	mustRecord(t, other, nil, cfg, now)
	mustRecord(t, other, []marktplaats.Product{sample("m2", 18000)}, cfg, now.Add(2*time.Second))
	mustRecord(t, s, []marktplaats.Product{sample("m2", 17000)}, cfg, now.Add(3*time.Second))
	items, _ = s.SellerMessages(context.Background(), "", "")
	if len(items) != 1 {
		t.Fatal("duplicate introduction across watches or price drops")
	}
	cfg.Messaging.Mode = "off"
	mustRecord(t, s, []marktplaats.Product{sample("m3", 20000)}, cfg, now.Add(4*time.Second))
	cfg.Messaging.Mode = "drafts"
	mustRecord(t, s, []marktplaats.Product{sample("m3", 20000)}, cfg, now.Add(5*time.Second))
	items, _ = s.SellerMessages(context.Background(), "", "")
	if len(items) != 1 {
		t.Fatal("enabling drafts backfilled history")
	}
}
func TestSellerDraftFiltersPauseAndExpiry(t *testing.T) {
	s := testStore(t)
	cfg := manualTestConfig()
	cfg.Messaging = config.DefaultMessaging()
	cfg.Messaging.Mode = "drafts"
	cfg.Notifications.MaxPrice = ptr(marktplaats.Money(25000))
	now := time.Now().Add(-2 * time.Hour)
	mustRecord(t, s, nil, cfg, now)
	reserved := sample("m1", 20000)
	reserved.Reserved = true
	bid := sample("m2", 20000)
	bid.PriceType = "MIN_BID"
	mustRecord(t, s, []marktplaats.Product{reserved, bid, sample("m3", 30000), sample("m4", 20000)}, cfg, now.Add(time.Second))
	items, _ := s.SellerMessages(context.Background(), "", "")
	if len(items) != 1 || items[0].State != "expired" {
		t.Fatalf("filters/expiry: %+v", items)
	}
	execSQL(t, s, `UPDATE app_state SET messaging_paused = true`)
	mustRecord(t, s, []marktplaats.Product{sample("m5", 20000)}, cfg, time.Now())
	items, _ = s.SellerMessages(context.Background(), "", "")
	if len(items) != 1 {
		t.Fatal("paused generation created a draft")
	}
}
func TestSellerTemplateAndUnsupportedMode(t *testing.T) {
	cfg := config.DefaultMessaging()
	cfg.Mode = "automatic"
	if cfg.Validate() == nil {
		t.Fatal("automatic mode accepted")
	}
	cfg.Mode = "drafts"
	cfg.Template = "Hello {password}"
	if cfg.Validate() == nil {
		t.Fatal("unknown placeholder accepted")
	}
	p := sample("m1", 20000)
	p.Title = "{city}"
	if result := renderSellerMessage("{title} - {city}", p); result != "{city} - Utrecht" {
		t.Fatal("recursive substitution", result)
	}
}
