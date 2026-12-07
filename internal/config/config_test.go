package config

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"marktplaats-monitor/internal/marktplaats"
)

func TestConfigAndQueryParameters(t *testing.T) {
	c := manualTestConfig()
	c.Search.Query = "steam deck & dock"
	c.Search.ParentCategoryID = ptr(356)
	c.Search.CategoryID = ptr(2954)
	c.Search.Postcode = "1011 ab"
	c.Search.DistanceMeters = ptr(25000)
	c.Search.MinPrice = ptr(marktplaats.Money(10001))
	c.Search.MaxPrice = ptr(marktplaats.Money(25000))
	c.Search.AttributeIDs = []int{32}
	c.Search.AttributeKeys = []string{"custom:value"}
	c.Search.AttributeRanges = []string{"storage:500:1000"}
	c.Search.OfferedSince = "2026-08-30T10:00:00Z"
	c.Search.ExtraParams = map[string][]string{"customFilter": {"a", "b"}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	v := c.Search.Values()
	for key, want := range map[string]string{"query": "steam deck & dock", "l1CategoryId": "356", "l2CategoryId": "2954", "postcode": "1011AB", "distanceMeters": "25000", "sortOrder": "DECREASING"} {
		if v.Get(key) != want {
			t.Errorf("%s=%q, want %q", key, v.Get(key), want)
		}
	}
	if !Contains(v["attributeRanges[]"], "PriceCents:10001:25000") || !Contains(v["attributesById[]"], "32") || len(v["customFilter"]) != 2 {
		t.Fatal("lost range, attribute or multi-value extra parameter")
	}
	decoded, _ := url.ParseQuery(v.Encode())
	if decoded.Get("query") != c.Search.Query {
		t.Fatal("query encoding corrupted input")
	}
}
func TestInvalidConfig(t *testing.T) {
	cases := map[string]func(*Config){
		"child category without parent": func(c *Config) { c.Search.CategoryID = ptr(2954) },
		"reversed search prices": func(c *Config) {
			c.Search.MinPrice = ptr(marktplaats.Money(400))
			c.Search.MaxPrice = ptr(marktplaats.Money(300))
		},
		"reversed notify prices": func(c *Config) {
			c.Notifications.MinPrice = ptr(marktplaats.Money(400))
			c.Notifications.MaxPrice = ptr(marktplaats.Money(300))
		},
		"distance without postcode": func(c *Config) { c.Search.DistanceMeters = ptr(1000) },
		"fast polling":              func(c *Config) { c.Monitor.IntervalSeconds = 1 },
		"override typed parameter":  func(c *Config) { c.Search.ExtraParams["query"] = []string{"override"} },
		"placeholder price type":    func(c *Config) { c.Notifications.AllowedPriceTypes = []string{"FAST_BID"} },
		"empty keyword":             func(c *Config) { c.Notifications.IncludeKeywords = []string{" "} },
		"attribute ID beyond int32": func(c *Config) { c.Search.AttributeIDs = []int{1 << 31} },
		"category beyond int32":     func(c *Config) { c.Search.ParentCategoryID = ptr(1<<32 + 1) },
		"distance beyond int32":     func(c *Config) { c.Search.Postcode, c.Search.DistanceMeters = "1011AB", ptr(1<<31) },
		"NUL in query":              func(c *Config) { c.Search.Query = "ps5\x00" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := manualTestConfig()
			mutate(&c)
			if c.Validate() == nil {
				t.Fatal("invalid settings accepted")
			}
		})
	}
}
func TestConfigRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, []byte(`{"notificationz":{}}`), 0600)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("typo accepted")
	}
}

func TestConfigRejectsNullObjects(t *testing.T) {
	for _, input := range []string{`null`, `{"search":null}`, `{"monitor":null}`, `{"notifications":null}`} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestSearchParsesAndDoesOneRequest(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("query") != "ps5" {
			t.Error("wrong query")
		}
		if r.Header.Get("Cookie") != "" {
			t.Error("unexpected cookie")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"listings":[{"itemId":"m123","title":"PS5","description":"console","vipUrl":"/v/games/m123-ps5","priceInfo":{"priceCents":24999,"priceType":"FIXED"},"location":{"cityName":"Utrecht","distanceMeters":-1000},"categoryId":2954,"priorityProduct":"NONE"}]}`)
	}))
	defer server.Close()
	client := &marktplaats.Marktplaats{HTTP: marktplaats.NewHTTPClient(), Endpoint: server.URL}
	result, err := client.Search(context.Background(), manualTestConfig().Search)
	if err != nil || len(result.Products) != 1 {
		t.Fatalf("%v %v", result, err)
	}
	p := result.Products[0]
	if *p.PriceCents != 24999 || p.DistanceMeters != nil || p.Promoted || p.URL != "https://www.marktplaats.nl/v/games/m123-ps5" || calls.Load() != 1 {
		t.Fatal("bad normalization")
	}
}
func TestNotificationPriceRangeAndKeywords(t *testing.T) {
	n := manualTestConfig().Notifications
	n.MinPrice = ptr(marktplaats.Money(10000))
	n.MaxPrice = ptr(marktplaats.Money(25000))
	n.IncludeKeywords = []string{"PS5", "disc"}
	n.ExcludeKeywords = []string{"broken"}
	for _, test := range []struct {
		price int64
		match bool
	}{{9999, false}, {10000, true}, {25000, true}, {25001, false}} {
		if got := n.Matches(sample("m1", test.price)); got != test.match {
			t.Errorf("price %d: %v", test.price, got)
		}
	}
	p := sample("m1", 20000)
	p.Description = "Broken disc drive"
	if n.Matches(p) {
		t.Error("excluded keyword matched")
	}
	p.Description = "works"
	p.PriceType = "MIN_BID"
	if n.Matches(p) {
		t.Error("bid treated as asking price")
	}
	p.PriceType = "FIXED"
	p.Reserved = true
	n.ExcludeReserved = true
	if n.Matches(p) {
		t.Error("reserved item matched")
	}
	n.ExcludeReserved = false
	if !n.Matches(p) {
		t.Error("included reserved item did not match")
	}
	p.Reserved = false
	p.PriceCents = nil
	if n.Matches(p) {
		t.Error("unknown price matched")
	}
}
