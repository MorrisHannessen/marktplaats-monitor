package marktplaats

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
)

const searchEndpoint = "https://www.marktplaats.nl/lrp/api/search"

type RequestError struct {
	Message string
	// Reason is Message for the user to read, in either language: the
	// scrapers keep it as the last error or the stop reason. Optional.
	Reason     *i18n.Error
	RetryAfter time.Duration
	Stop       bool
	// The answer, when it wasn't a 200: Telegram explains itself in the body.
	// Error() shows neither.
	Status int
	Body   []byte
}

func (e *RequestError) Error() string { return e.Message }

func (e *RequestError) Unwrap() error {
	if e.Reason == nil {
		return nil
	}
	return e.Reason
}

func requestError(reason *i18n.Error, retryAfter time.Duration, stop bool) *RequestError {
	return &RequestError{Message: reason.Error(), Reason: reason, RetryAfter: retryAfter, Stop: stop}
}

func RetryAfter(value string, now time.Time) time.Duration {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && n >= 0 && n <= int64((1<<63-1)/int64(time.Second)) {
		return max(time.Second, time.Duration(n)*time.Second)
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(time.Second, date.Sub(now))
	}
	return 5 * time.Minute
}

func NewHTTPClient() *http.Client {
	return &http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func RequestJSON(ctx context.Context, client *http.Client, method, endpoint string, payload any, target any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return errors.New("cannot encode request")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return errors.New("cannot construct request")
	}
	req.Header.Set("User-Agent", "PersonalListingMonitor/0.2")
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// url.Error includes the Telegram token. Do not wrap or log it.
		return requestError(requestFailed(client, err, i18n.E("marktplaats.network_failed")), 5*time.Minute, false)
	}
	defer response.Body.Close()
	b, err := io.ReadAll(io.LimitReader(response.Body, 5_000_001))
	if err != nil {
		return requestError(i18n.E("marktplaats.response_interrupted"), 5*time.Minute, false)
	}
	if response.StatusCode == 429 || response.StatusCode >= 500 {
		delay := RetryAfter(response.Header.Get("Retry-After"), time.Now())
		var extra struct {
			Parameters struct {
				RetryAfter int64 `json:"retry_after"`
			} `json:"parameters"`
		}
		if json.Unmarshal(b, &extra) == nil && extra.Parameters.RetryAfter > 0 {
			delay = max(delay, RetryAfter(strconv.FormatInt(extra.Parameters.RetryAfter, 10), time.Now()))
		}
		refused := requestError(i18n.E("marktplaats.http_delayed", response.StatusCode), delay, false)
		refused.Status, refused.Body = response.StatusCode, b
		return refused
	}
	if response.StatusCode != http.StatusOK {
		refused := requestError(i18n.E("marktplaats.http_stopped", response.StatusCode), 0, true)
		refused.Status, refused.Body = response.StatusCode, b
		return refused
	}
	if len(b) > 5_000_000 || !strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "json") {
		return requestError(i18n.E("marktplaats.unexpected_response"), 0, true)
	}
	if err := json.Unmarshal(b, target); err != nil {
		return requestError(i18n.E("marktplaats.unexpected_json"), 0, true)
	}
	return nil
}

type Product struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	Description    string `json:"description"`
	URL            string `json:"url"`
	PriceCents     *int64 `json:"price_cents"`
	PriceType      string `json:"price_type"`
	City           string `json:"city"`
	CategoryID     int    `json:"category_id"`
	DistanceMeters *int   `json:"distance_meters"`
	Reserved       bool   `json:"reserved"`
	Promoted       bool   `json:"promoted"`
	Seller         Seller `json:"seller"`
	// "Ophalen", "Verzenden" or "Ophalen of Verzenden" as stated by the seller.
	Delivery string `json:"delivery,omitempty"`
	Abroad   bool   `json:"abroad,omitempty"`
	// Map position of the stated location; CountryLevel means only "Nederland".
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	CountryLevel bool     `json:"country_level,omitempty"`
	ImageURL     string   `json:"image_url,omitempty"`

	// Stored in MongoDB with the listing, not part of the API.
	ImageURLs  []string        `json:"-"`
	Attributes []Attribute     `json:"-"`
	Raw        json.RawMessage `json:"-"`
	// ShowsWebsite: the seller shows a company website (Seller.Business also
	// counts Admarkt adverts).
	ShowsWebsite bool `json:"-"`
}

// Attribute is one key/value pair of a search result's attributes.
type Attribute struct {
	Key   string
	Value string
}

// Seller fields come from search results. Business means a Marktplaats
// Admarkt advert or a seller showing a company website.
type Seller struct {
	ID       int64  `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Verified bool   `json:"verified,omitempty"`
	Business bool   `json:"business,omitempty"`
}

func (p Product) PriceLabel() string {
	if p.PriceCents != nil {
		if p.PriceType == "FIXED" {
			return "EUR " + Money(*p.PriceCents).String() + " asking price"
		}
		if p.PriceType == "MIN_BID" {
			return "Bids from EUR " + Money(*p.PriceCents).String()
		}
	}
	return "No fixed price (" + p.PriceType + ")"
}

type searchResponse struct {
	Listings         json.RawMessage `json:"listings"`
	HasErrors        bool            `json:"hasErrors"`
	TotalResultCount int             `json:"totalResultCount"`
}
type rawListing struct {
	ID          string `json:"itemId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	VIPURL      string `json:"vipUrl"`
	Price       struct {
		Cents *int64 `json:"priceCents"`
		Type  string `json:"priceType"`
	} `json:"priceInfo"`
	Location struct {
		City         string   `json:"cityName"`
		Distance     *int     `json:"distanceMeters"`
		Abroad       bool     `json:"abroad"`
		CountryLevel bool     `json:"onCountryLevel"`
		Latitude     *float64 `json:"latitude"`
		Longitude    *float64 `json:"longitude"`
	} `json:"location"`
	ImageURLs  []string `json:"imageUrls"`
	CategoryID int      `json:"categoryId"`
	Reserved   bool     `json:"reserved"`
	Priority   string   `json:"priorityProduct"`
	Seller     struct {
		ID          int64  `json:"sellerId"`
		Name        string `json:"sellerName"`
		Verified    bool   `json:"isVerified"`
		ShowWebsite bool   `json:"showWebsiteUrl"`
	} `json:"sellerInformation"`
	Attributes []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"attributes"`
}

// SearchResult is one page of search results.
type SearchResult struct {
	Products []Product
	// Total is the number of listings Marktplaats reported for the search,
	// across all pages.
	Total int
}

func parseProducts(response searchResponse) ([]Product, error) {
	fail := func() ([]Product, error) {
		return nil, requestError(i18n.E("marktplaats.search_changed"), 0, true)
	}
	if response.HasErrors || len(response.Listings) == 0 || string(response.Listings) == "null" {
		return fail()
	}
	var rows []rawListing
	var raws []json.RawMessage
	if json.Unmarshal(response.Listings, &rows) != nil || json.Unmarshal(response.Listings, &raws) != nil || len(raws) != len(rows) {
		return fail()
	}
	base, _ := url.Parse("https://www.marktplaats.nl")
	products := make([]Product, 0, len(rows))
	seen := map[string]bool{}
	for i, row := range rows {
		if !regexp.MustCompile(`^[ma]\d+$`).MatchString(row.ID) || strings.TrimSpace(row.Title) == "" || row.VIPURL == "" {
			return fail()
		}
		ref, err := url.Parse(row.VIPURL)
		if err != nil {
			return fail()
		}
		link := base.ResolveReference(ref)
		if link.Scheme != "https" || link.Host != "www.marktplaats.nl" || link.User != nil {
			return fail()
		}
		if row.Price.Cents != nil && (*row.Price.Cents < 0 || *row.Price.Cents > 99999999999) {
			return fail()
		}
		if row.Price.Type == "" {
			row.Price.Type = "UNKNOWN"
		}
		if row.Location.Distance != nil && *row.Location.Distance < 0 {
			row.Location.Distance = nil
		}
		if seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		p := Product{ID: row.ID, Title: row.Title, Description: row.Description, URL: link.String(), PriceCents: row.Price.Cents, PriceType: row.Price.Type,
			City: row.Location.City, CategoryID: row.CategoryID, DistanceMeters: row.Location.Distance, Reserved: row.Reserved,
			Promoted: row.Priority != "" && row.Priority != "NONE" && row.Priority != "STANDARD", Abroad: row.Location.Abroad, CountryLevel: row.Location.CountryLevel,
			ImageURLs: row.ImageURLs, Raw: raws[i], ShowsWebsite: row.Seller.ShowWebsite, Attributes: []Attribute{}}
		if p.ImageURLs == nil {
			p.ImageURLs = []string{}
		}
		if row.Location.Latitude != nil && row.Location.Longitude != nil && (*row.Location.Latitude != 0 || *row.Location.Longitude != 0) {
			p.Latitude, p.Longitude = row.Location.Latitude, row.Location.Longitude
		}
		if len(row.ImageURLs) > 0 {
			if _, err := PhotoURL(row.ImageURLs[0], PhotoHashSize); err == nil {
				p.ImageURL = row.ImageURLs[0]
			}
		}
		if row.Seller.ID > 0 {
			p.Seller = Seller{ID: row.Seller.ID, Name: row.Seller.Name, Verified: row.Seller.Verified, Business: strings.HasPrefix(row.ID, "a") || row.Seller.ShowWebsite}
		}
		for _, attribute := range row.Attributes {
			p.Attributes = append(p.Attributes, Attribute{Key: attribute.Key, Value: attribute.Value})
			if attribute.Key == "delivery" {
				p.Delivery = attribute.Value
			}
		}
		products = append(products, p)
	}
	return products, nil
}

type Searcher interface {
	Search(context.Context, SearchConfig) (SearchResult, error)
}
type Marktplaats struct {
	HTTP     *http.Client
	Endpoint string
}

func (m *Marktplaats) Search(ctx context.Context, search SearchConfig) (SearchResult, error) {
	endpoint := m.Endpoint
	if endpoint == "" {
		endpoint = searchEndpoint
	}
	var response searchResponse
	if err := RequestJSON(ctx, m.HTTP, http.MethodGet, endpoint+"?"+search.Values().Encode(), nil, &response); err != nil {
		return SearchResult{}, err
	}
	products, err := parseProducts(response)
	return SearchResult{Products: products, Total: response.TotalResultCount}, err
}
