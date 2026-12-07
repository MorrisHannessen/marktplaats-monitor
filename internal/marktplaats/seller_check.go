package marktplaats

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// Seller checks add at most a few small requests per collection cycle, only
// for listings that are about to alert or were saved as deals. Results are
// cached: listing pages once per listing (one that keeps failing is given up
// after three tries, an hour apart), seller profiles for a week. Any
// failure skips the check; it never stops collection or delays an alert.
const (
	SellerChecksPerCycle = 3
	SellerCheckTTL       = 7 * 24 * time.Hour
	sellerCheckGap       = 3 * time.Second
	sellerCheckPause     = time.Hour
	listingPageAttempts  = 3
	listingPageLimit     = 3_000_000
)

type ListingInspector interface {
	CheckListing(context.Context, Product) (ListingCheck, error)
	CheckSeller(context.Context, int64) (SellerCheck, error)
	Photo(ctx context.Context, url, size string) ([]byte, error)
}

// MarktplaatsInspector is shared by all watches so its request spacing and
// back-off apply to the whole process.
type MarktplaatsInspector struct {
	HTTP      *http.Client
	Base      string // Tests only; defaults to https://www.marktplaats.nl.
	PhotoBase string // Tests only; replaces https://images.marktplaats.com.
	Now       func() time.Time

	mu           sync.Mutex
	last         time.Time
	pausedUntil  time.Time
	pageFailures map[string]int // failed page attempts per listing ID
}

var ErrSellerChecksPaused = errors.New("seller checks paused after a refused request")

// ErrListingUnreadable marks a listing page that is gone, or that failed
// listingPageAttempts times; the listing is checked without it. Any other
// CheckListing error is worth another try, after the pause it caused.
var ErrListingUnreadable = errors.New("listing page unreadable")

type unreadable struct{ error }

func (e unreadable) Is(target error) bool { return target == ErrListingUnreadable }
func (e unreadable) Unwrap() error        { return e.error }

func (m *MarktplaatsInspector) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *MarktplaatsInspector) base() string {
	if m.Base != "" {
		return m.Base
	}
	return "https://www.marktplaats.nl"
}

// wait spaces requests and refuses while paused after a refusal.
func (m *MarktplaatsInspector) wait(ctx context.Context) error {
	m.mu.Lock()
	if m.now().Before(m.pausedUntil) {
		m.mu.Unlock()
		return ErrSellerChecksPaused
	}
	delay := m.last.Add(sellerCheckGap).Sub(m.now())
	m.last = m.now().Add(max(0, delay))
	m.mu.Unlock()
	if delay > 0 {
		return WaitContext(ctx, delay)
	}
	return nil
}

func (m *MarktplaatsInspector) failed(err error) error {
	var requestErr *RequestError
	if errors.As(err, &requestErr) {
		m.mu.Lock()
		m.pausedUntil = m.now().Add(max(sellerCheckPause, requestErr.RetryAfter))
		m.mu.Unlock()
	}
	return err
}

// retryLater pauses page requests, as any refused request does, and counts
// the failure against the listing. A page that keeps failing (a redirect, a
// challenge page, a proxy that cannot load it) is given up after
// listingPageAttempts, so it does not hold up the listings after it for good.
func (m *MarktplaatsInspector) retryLater(itemID string, err *RequestError) error {
	m.failed(err)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pageFailures == nil || len(m.pageFailures) >= 1000 {
		m.pageFailures = map[string]int{}
	}
	m.pageFailures[itemID]++
	if m.pageFailures[itemID] < listingPageAttempts {
		return err
	}
	delete(m.pageFailures, itemID)
	return unreadable{fmt.Errorf("%s; gave up after %d attempts", err.Message, listingPageAttempts)}
}

func (m *MarktplaatsInspector) forget(itemID string) {
	m.mu.Lock()
	delete(m.pageFailures, itemID)
	m.mu.Unlock()
}

func (m *MarktplaatsInspector) CheckSeller(ctx context.Context, id int64) (SellerCheck, error) {
	var out SellerCheck
	if id <= 0 {
		return out, errors.New("listing has no seller ID")
	}
	if err := m.wait(ctx); err != nil {
		return out, err
	}
	var raw struct {
		Bank    *bool `json:"bankAccount"`
		Phone   bool  `json:"phoneNumber"`
		ID      bool  `json:"identification"`
		Reviews []struct {
			Count  int     `json:"numberOfReviews"`
			Rating float64 `json:"rating"`
		} `json:"reviews"`
	}
	if err := RequestJSON(ctx, m.HTTP, http.MethodGet, fmt.Sprintf("%s/v/api/seller-profile/%d", m.base(), id), nil, &raw); err != nil {
		return out, m.failed(err)
	}
	if raw.Bank == nil {
		return out, m.failed(&RequestError{Message: "seller profile response changed"})
	}
	out = SellerCheck{BankVerified: *raw.Bank, PhoneVerified: raw.Phone, IDVerified: raw.ID, CheckedMS: m.now().UnixMilli()}
	for _, review := range raw.Reviews {
		out.Reviews += review.Count
		if review.Count > 0 {
			out.Rating = review.Rating
		}
	}
	return out, nil
}

func (m *MarktplaatsInspector) CheckListing(ctx context.Context, p Product) (ListingCheck, error) {
	var out ListingCheck
	link, err := url.Parse(p.URL)
	if err != nil || link.Scheme != "https" || link.Host != "www.marktplaats.nl" {
		return out, unreadable{errors.New("listing URL is not a Marktplaats URL")}
	}
	if err := m.wait(ctx); err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.base()+link.EscapedPath(), nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("User-Agent", "PersonalListingMonitor/0.2")
	req.Header.Set("Accept", "text/html")
	response, err := m.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, m.retryLater(p.ID, requestError(requestFailed(m.HTTP, err, i18n.E("marktplaats.listing_page_failed")), 5*time.Minute, false))
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		m.forget(p.ID)
		return out, unreadable{errors.New("listing removed")}
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/html") {
		return out, m.retryLater(p.ID, &RequestError{Message: fmt.Sprintf("listing page HTTP %d", response.StatusCode), RetryAfter: RetryAfter(response.Header.Get("Retry-After"), m.now())})
	}
	page, err := io.ReadAll(io.LimitReader(response.Body, listingPageLimit))
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, m.retryLater(p.ID, &RequestError{Message: "listing page interrupted", RetryAfter: 5 * time.Minute})
	}
	// A page that is not the listing may be a challenge page, which can pass.
	out, err = parseListingPage(page, p.ID)
	if err != nil {
		return out, m.retryLater(p.ID, &RequestError{Message: err.Error()})
	}
	m.forget(p.ID)
	out.CheckedMS = m.now().UnixMilli()
	return out, nil
}

// parseListingPage reads the page's embedded listing state and its rendered
// description. Search results only carry the first ~200 description characters.
func parseListingPage(page []byte, itemID string) (ListingCheck, error) {
	var out ListingCheck
	marker := []byte("window.__CONFIG__")
	start := bytes.Index(page, marker)
	if start < 0 {
		return out, errors.New("listing page format changed")
	}
	rest := page[start+len(marker):]
	if eq := bytes.IndexByte(rest, '='); eq >= 0 && eq < 5 {
		rest = rest[eq+1:]
	}
	var state struct {
		Listing struct {
			ItemID string `json:"itemId"`
			Seller struct {
				ActiveYears *int   `json:"activeYears"`
				SellerType  string `json:"sellerType"`
				Location    struct {
					CountryLevel bool `json:"isOnCountryLevel"`
				} `json:"location"`
			} `json:"seller"`
			Gallery struct {
				ImageURLs []string `json:"imageUrls"`
			} `json:"gallery"`
			Stats struct {
				Views     int    `json:"viewCount"`
				Favorites int    `json:"favoritedCount"`
				Since     string `json:"since"`
			} `json:"stats"`
			BuyerProtection *bool `json:"buyersProtectionAllowed"`
			BuyItNow        bool  `json:"buyItNowEnabled"`
			BidsInfo        struct {
				Bids []struct {
					Value int64  `json:"value"`
					Date  string `json:"date"`
				} `json:"bids"`
			} `json:"bidsInfo"`
		} `json:"listing"`
	}
	if err := json.NewDecoder(bytes.NewReader(rest)).Decode(&state); err != nil || state.Listing.ItemID != itemID {
		return out, errors.New("listing page format changed")
	}
	l := state.Listing
	out.ActiveYears = l.Seller.ActiveYears
	out.Business = l.Seller.SellerType != "" && l.Seller.SellerType != "CONSUMER"
	out.Images = len(l.Gallery.ImageURLs)
	for _, raw := range l.Gallery.ImageURLs {
		if _, err := PhotoURL(raw, PhotoHashSize); err == nil && len(out.ImageURLs) < 8 {
			out.ImageURLs = append(out.ImageURLs, raw)
		}
	}
	if since, err := time.Parse(time.RFC3339, l.Stats.Since); err == nil {
		out.PostedMS = since.UnixMilli()
	}
	out.Views, out.Favorites = l.Stats.Views, l.Stats.Favorites
	out.BuyerProtection, out.BuyItNow, out.CountryLevel = l.BuyerProtection, l.BuyItNow, l.Seller.Location.CountryLevel
	for _, bid := range l.BidsInfo.Bids {
		if at, err := time.Parse(time.RFC3339, bid.Date); err == nil && bid.Value > 0 {
			out.Bids = append(out.Bids, Bid{Cents: bid.Value, At: at})
		}
	}
	if i := bytes.Index(page, []byte(`data-collapsable="description">`)); i >= 0 {
		body := page[i+len(`data-collapsable="description">`):]
		if end := bytes.Index(body, []byte("</div>")); end >= 0 {
			body = body[:end]
		}
		text := CachedRegexp(`<br\s*/?>|</p>`).ReplaceAllString(string(body), "\n")
		text = html.UnescapeString(CachedRegexp(`<[^>]*>`).ReplaceAllString(text, " "))
		if runes := []rune(text); len(runes) > 5000 {
			text = string(runes[:5000])
		}
		out.Description = strings.TrimSpace(text)
	}
	return out, nil
}
