package marktplaats

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchParsesSellerDeliveryAndAbroad(t *testing.T) {
	body := `[{"itemId":"m1","title":"PS5","vipUrl":"/v/m1-ps5","priceInfo":{"priceCents":30000,"priceType":"FIXED"},
 "location":{"cityName":"Utrecht","abroad":true},"sellerInformation":{"sellerId":45466020,"sellerName":"Alvin","showWebsiteUrl":false,"isVerified":false},
 "attributes":[{"key":"condition","value":"Nieuw"},{"key":"delivery","value":"Verzenden"}]},
 {"itemId":"a2","title":"PS5 game","vipUrl":"/v/a2-game","priceInfo":{"priceCents":2000,"priceType":"FIXED"},"location":{"cityName":"Delft"},
 "sellerInformation":{"sellerId":16547648,"sellerName":"Shop.nl","showWebsiteUrl":true}}]`
	products, err := parseProducts(searchResponse{Listings: json.RawMessage(body)})
	if err != nil || len(products) != 2 {
		t.Fatal(products, err)
	}
	p := products[0]
	if p.Seller != (Seller{ID: 45466020, Name: "Alvin"}) || p.Delivery != "Verzenden" || !p.Abroad {
		t.Fatalf("%+v", p)
	}
	if !products[1].Seller.Business {
		t.Fatal("Admarkt seller not recognised as a business")
	}
}

func scamProduct(description string) Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}

const listingPageFixture = `<html><head><script>window.__CONFIG__ = {"listing":{"itemId":"m1","seller":{"id":7,"activeYears":0,"sellerType":"CONSUMER"},
"gallery":{"imageUrls":["//a","//b"]}}};</script></head><body>
<div data-collapsable="description">Nieuw in doos.<br>App me op &#43;44 7911 123456</div></body></html>`

func TestParseListingPage(t *testing.T) {
	got, err := parseListingPage([]byte(listingPageFixture), "m1")
	if err != nil || got.ActiveYears == nil || *got.ActiveYears != 0 || got.Images != 2 || got.Business || got.Description != "Nieuw in doos.\nApp me op +44 7911 123456" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := parseListingPage([]byte(listingPageFixture), "m2"); err == nil {
		t.Fatal("accepted a page for another listing")
	}
	if _, err := parseListingPage([]byte("<html>captcha</html>"), "m1"); err == nil {
		t.Fatal("accepted a page without listing data")
	}
}

func TestInspectorFetchesAndPausesAfterRefusal(t *testing.T) {
	var calls atomic.Int32
	refuse := atomic.Bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if refuse.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.URL.Path == "/v/api/seller-profile/7" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"bankAccount":true,"phoneNumber":false,"identification":false,"reviews":[{"numberOfReviews":3,"rating":4.5}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, listingPageFixture)
	}))
	defer server.Close()
	now := time.Now()
	m := &MarktplaatsInspector{HTTP: server.Client(), Base: server.URL, Now: func() time.Time { now = now.Add(time.Minute); return now }}
	seller, err := m.CheckSeller(context.Background(), 7)
	if err != nil || !seller.BankVerified || seller.PhoneVerified || seller.Reviews != 3 || seller.Rating != 4.5 {
		t.Fatalf("%+v %v", seller, err)
	}
	listing, err := m.CheckListing(context.Background(), scamProduct(""))
	if err != nil || listing.Images != 2 {
		t.Fatalf("%+v %v", listing, err)
	}
	if _, err := m.CheckListing(context.Background(), Product{ID: "m1", URL: "https://example.com/v/m1"}); err == nil {
		t.Fatal("fetched a non-Marktplaats URL")
	}
	refuse.Store(true)
	if _, err := m.CheckSeller(context.Background(), 7); err == nil {
		t.Fatal("refusal not reported")
	}
	before := calls.Load()
	if _, err := m.CheckSeller(context.Background(), 7); err != ErrSellerChecksPaused || calls.Load() != before {
		t.Fatal("checks continued after a refusal", err)
	}
}

const richListingFixture = `<html><script>window.__CONFIG__ = {"listing":{"itemId":"m1","seller":{"id":7,"activeYears":3,"sellerType":"CONSUMER","location":{"isOnCountryLevel":true}},
"gallery":{"imageUrls":["//images.marktplaats.com/api/v1/l/images/aa?rule=ecg_mp_eps$_#.jpg","//elsewhere.example/b.jpg"]},
"stats":{"favoritedCount":4,"viewCount":120,"since":"2026-10-10T12:48:50Z"},"buyersProtectionAllowed":false,"buyItNowEnabled":true}};</script></html>`

func TestParseListingPageDetails(t *testing.T) {
	got, err := parseListingPage([]byte(richListingFixture), "m1")
	if err != nil || got.Images != 2 || len(got.ImageURLs) != 1 || got.Views != 120 || got.Favorites != 4 || !got.BuyItNow || got.BuyerProtection == nil || *got.BuyerProtection || !got.CountryLevel {
		t.Fatalf("%+v %v", got, err)
	}
	if time.UnixMilli(got.PostedMS).UTC().Format(time.RFC3339) != "2026-10-10T12:48:50Z" {
		t.Fatal(got.PostedMS)
	}
	if got.Bids != nil {
		t.Fatalf("bids on a fixed price: %+v", got.Bids)
	}
}

// A bid listing's page shows its bids: the amounts and dates are read, not
// who bid. A bid without a readable date is left out.
func TestParseListingPageBids(t *testing.T) {
	page := `<html><script>window.__CONFIG__ = {"listing":{"itemId":"m2","seller":{"id":7},"bidsInfo":{"isBiddingEnabled":true,"currentMinimumBid":68900,"bids":[
{"id":1,"value":70000,"date":"2026-10-18T19:06:20Z","user":{"id":42,"nickname":"Someone"}},
{"id":2,"value":50000,"date":"2026-09-17T10:14:53Z","user":{"id":43,"nickname":"Else"}},
{"id":3,"value":49000,"date":"yesterday","user":{"id":44,"nickname":"Third"}}]},
"priceInfo":{"priceCents":68900,"priceType":"MIN_BID"}}};</script></html>`
	got, err := parseListingPage([]byte(page), "m2")
	if err != nil {
		t.Fatal(err)
	}
	want := []Bid{{70000, time.Date(2026, 10, 18, 19, 6, 20, 0, time.UTC)}, {50000, time.Date(2026, 9, 17, 10, 14, 53, 0, time.UTC)}}
	if len(got.Bids) != 2 || got.Bids[0].Cents != want[0].Cents || !got.Bids[0].At.Equal(want[0].At) || got.Bids[1].Cents != want[1].Cents || !got.Bids[1].At.Equal(want[1].At) {
		t.Fatalf("%+v", got.Bids)
	}
}

func TestSearchParsesLocationAndPhoto(t *testing.T) {
	body := `[{"itemId":"m1","title":"Mac mini","vipUrl":"/v/m1","priceInfo":{"priceCents":30000,"priceType":"FIXED"},
 "location":{"cityName":"Vaals","onCountryLevel":false,"latitude":50.77,"longitude":6.02},
 "imageUrls":["//images.marktplaats.com/api/v1/l/images/aa?rule=ecg_mp_eps$_82.jpg"]}]`
	products, err := parseProducts(searchResponse{Listings: json.RawMessage(body)})
	if err != nil || products[0].Latitude == nil || *products[0].Latitude != 50.77 || products[0].ImageURL == "" {
		t.Fatalf("%+v %v", products, err)
	}
}

// A removed listing is given up at once. Any other failure pauses page
// requests and is tried again after the pause, at most listingPageAttempts
// times, so one listing cannot hold up the ones after it for good.
func TestListingPageFailuresAreRetriedThenGivenUp(t *testing.T) {
	respond := func(status int, contentType, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", contentType)
			if status == http.StatusMovedPermanently {
				w.Header().Set("Location", "/elsewhere")
			}
			w.WriteHeader(status)
			io.WriteString(w, body)
		}
	}
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		removed bool
	}{
		"404":            {respond(404, "text/html", ""), true},
		"410":            {respond(410, "text/html", ""), true},
		"403":            {respond(403, "text/html", ""), false},
		"500":            {respond(500, "text/html", ""), false},
		"redirect":       {respond(301, "text/html", ""), false},
		"not HTML":       {respond(200, "application/json", "{}"), false},
		"challenge page": {respond(200, "text/html", "<html>Even geduld</html>"), false},
	} {
		server := httptest.NewServer(test.handler)
		now := time.Now()
		m := &MarktplaatsInspector{HTTP: NewHTTPClient(), Base: server.URL, Now: func() time.Time { return now }}
		for attempt := 1; attempt <= listingPageAttempts; attempt++ {
			_, err := m.CheckListing(context.Background(), scamProduct(""))
			if gaveUp := errors.Is(err, ErrListingUnreadable); err == nil || gaveUp != (test.removed || attempt == listingPageAttempts) {
				t.Errorf("%s, attempt %d: %v", name, attempt, err)
			}
			if test.removed {
				break
			}
			if _, err := m.CheckListing(context.Background(), scamProduct("")); err != ErrSellerChecksPaused {
				t.Errorf("%s, attempt %d: page requests not paused: %v", name, attempt, err)
			}
			now = now.Add(sellerCheckPause + time.Minute)
		}
		server.Close()
	}
}
