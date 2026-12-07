package scraper

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/store"
)

func TestSearchLogsEveryReturnedProductOnEveryQuery(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&output, nil)).With("watch_id", "console-watch")
	products := []marktplaats.Product{sample("m1", 24500), sample("m2", 6000), {ID: "m3", Title: "PS5 bids", PriceType: "BID"}}
	products[0].Title = "PS5 Slim + 2 controllers"
	products[1].Title = "Controller only\nfor PS5\x1b[31m"
	products[0].Description = "PRIVATE DESCRIPTION MUST NOT BE LOGGED"
	f := &fakeSearcher{Products: products}
	cfg := config.DefaultConfig().Search
	cfg.SortBy, cfg.SortOrder, cfg.Offset = "PRICE", "INCREASING", 50
	for range 2 {
		got, err := SearchWithLogs(context.Background(), f, cfg, logger, nil)
		if err != nil || len(got.Products) != len(products) {
			t.Fatalf("search changed: %v %v", got, err)
		}
	}
	logs := output.String()
	for _, want := range []string{`msg="search started"`, `msg="search results"`, `found=3`, `duration_ms=`, `watch_id=console-watch`, `query=ps5`, `sort_by=PRICE`, `sort_order=INCREASING`, `offset=50`, `limit=50`, `title="PS5 Slim + 2 controllers"`, `price="EUR 245.00 asking price"`, `price="No fixed price (BID)"`, `title="Controller only\nfor PS5\x1b[31m"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("missing %q in logs: %s", want, logs)
		}
	}
	if f.Calls != 2 || strings.Count(logs, `msg="product found"`) != 6 || strings.Count(logs, "\n") != 10 {
		t.Fatalf("missing repeats or unsafe multiline logging: calls=%d logs=%s", f.Calls, logs)
	}
	if strings.Contains(logs, products[0].Description) || strings.Contains(logs, products[0].URL) || strings.ContainsRune(logs, '\x1b') {
		t.Fatal("unexpected payload or raw terminal control in logs")
	}
}

func TestSearchLogsEmptyFailureAndCancellation(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		cancel bool
		want   string
	}{
		{name: "empty", want: `found=0`},
		{name: "failure", err: &marktplaats.RequestError{Message: "HTTP 429; request delayed", RetryAfter: time.Minute}, want: `msg="search failed"`},
		{name: "cancelled", err: context.Canceled, cancel: true, want: `msg="search cancelled"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				cancel()
			}
			f := &fakeSearcher{Err: test.err}
			_, err := SearchWithLogs(ctx, f, config.DefaultConfig().Search, slog.New(slog.NewTextHandler(&output, nil)), nil)
			if !errors.Is(err, test.err) || f.Calls != 1 {
				t.Fatalf("search behavior changed: calls=%d err=%v", f.Calls, err)
			}
			logs := output.String()
			if !strings.Contains(logs, test.want) || strings.Contains(logs, `msg="product found"`) || test.err != nil && strings.Contains(logs, `msg="search results"`) {
				t.Fatal(logs)
			}
		})
	}
}

func TestCycleLogsResultsBeforeFilteringAndStaysQuietDuringCooldown(t *testing.T) {
	s := testStore(t)
	cfg := config.DefaultConfig()
	cfg.Notifications.Enabled = false
	products := []marktplaats.Product{sample("m1", 20000), sample("m2", 6000)}
	products[1].Title = "PS5 controller only"
	f := &fakeSearcher{Products: products}
	var output bytes.Buffer
	now := time.Now()
	r := Runner{Store: asScraper(t, s), Config: cfg, Searcher: f, Logger: slog.New(slog.NewTextHandler(&output, nil)), Now: func() time.Time { return now }}
	for i := range 2 {
		if _, err := cycle(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
		logs := output.String()
		if strings.Count(logs, `msg="product found"`) != 2 || !strings.Contains(logs, "watch_id="+s.WatchID) || !strings.Contains(logs, `title="PS5 controller only"`) || !strings.Contains(logs, `msg="search complete"`) {
			t.Fatal(logs)
		}
		if i == 1 && (!strings.Contains(logs, "sort_by=PRICE") || !strings.Contains(logs, "new_ids=0")) {
			t.Fatalf("actual discovery window or repeat summary missing: %s", logs)
		}
		output.Reset()
		if _, err := cycle(context.Background(), &r); !errors.Is(err, store.ErrNotDue) || output.Len() != 0 {
			t.Fatalf("cooldown logged a fake query: err=%v logs=%s", err, output.String())
		}
		now = now.Add(time.Duration(cfg.Monitor.IntervalSeconds) * time.Second)
	}
	if f.Calls != 2 {
		t.Fatalf("extra searches: %d", f.Calls)
	}
}
