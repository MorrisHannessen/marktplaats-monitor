package marktplaats

import (
	"context"
	"errors"
	"fmt"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// Photo fingerprints catch scammers who reuse the same pictures under new
// accounts. A 64-bit difference hash survives Marktplaats re-encoding and
// resizing, so a few differing bits still count as the same photo. Hashes are
// shared by all watches and kept for half a year.
const (
	photoLimit    = 2_000_000
	PhotoHashSize = "82"
)

type PhotoMatch struct {
	ItemID     string `json:"item_id"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	SellerID   int64  `json:"seller_id"`
	SellerName string `json:"seller_name"`
	SeenMS     int64  `json:"seen_ms"`
}

// PhotoURL turns a gallery or search image URL into a fixed-size JPEG URL on
// the Marktplaats image host. Anything else is refused.
func PhotoURL(raw, size string) (string, error) {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	// Gallery URLs use "$_#" as the size placeholder, which would otherwise
	// parse as a fragment.
	rule := CachedRegexp(`\$_(#|\d+)\.jpg$`)
	if !rule.MatchString(raw) {
		return "", errors.New("image URL has no size rule")
	}
	link, err := url.Parse(rule.ReplaceAllString(raw, "$$_"+size+".jpg"))
	if err != nil || link.Scheme != "https" || link.Host != "images.marktplaats.com" || link.User != nil || link.Fragment != "" || !strings.HasSuffix(link.RawQuery, "$_"+size+".jpg") {
		return "", errors.New("not a Marktplaats image URL")
	}
	return link.String(), nil
}

// Photo downloads one listing image. The image host is a CDN separate from the
// listing pages, so a refused image never pauses seller checks.
func (m *MarktplaatsInspector) Photo(ctx context.Context, raw, size string) ([]byte, error) {
	link, err := PhotoURL(raw, size)
	if err != nil {
		return nil, err
	}
	if m.PhotoBase != "" {
		link = m.PhotoBase + strings.TrimPrefix(link, "https://images.marktplaats.com")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PersonalListingMonitor/0.2")
	response, err := m.HTTP.Do(req)
	if err != nil {
		return nil, requestFailed(m.HTTP, err, i18n.E("marktplaats.photo_failed"))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "image/jpeg") {
		return nil, fmt.Errorf("photo HTTP %d", response.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(response.Body, photoLimit+1))
	if err != nil || len(b) > photoLimit {
		return nil, errors.New("photo too large or interrupted")
	}
	return b, nil
}
