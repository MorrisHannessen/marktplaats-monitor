package marktplaats

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
)

// Money is stored as cents but represented as decimal euros in configuration.
type Money int64

func (m *Money) UnmarshalJSON(b []byte) error {
	s := string(b)
	if !regexp.MustCompile(`^\d{1,9}(\.\d{1,2})?$`).MatchString(s) {
		return i18n.E("config.money_invalid")
	}
	parts := strings.SplitN(s, ".", 2)
	euros, _ := strconv.ParseInt(parts[0], 10, 64)
	var cents int64
	if len(parts) == 2 {
		cents, _ = strconv.ParseInt((parts[1] + "0")[:2], 10, 64)
	}
	*m = Money(euros*100 + cents)
	return nil
}

func (m Money) MarshalJSON() ([]byte, error) { return []byte(m.String()), nil }
func (m Money) String() string               { return fmt.Sprintf("%d.%02d", int64(m)/100, int64(m)%100) }

type SearchConfig struct {
	Discovery        string              `json:"discovery"`
	Query            string              `json:"query"`
	IncludeReserved  bool                `json:"include_reserved"`
	ParentCategoryID *int                `json:"parent_category_id"`
	CategoryID       *int                `json:"category_id"`
	Postcode         string              `json:"postcode"`
	DistanceMeters   *int                `json:"distance_meters"`
	MinPrice         *Money              `json:"min_price_eur"`
	MaxPrice         *Money              `json:"max_price_eur"`
	SortBy           string              `json:"sort_by"`
	SortOrder        string              `json:"sort_order"`
	Limit            int                 `json:"limit"`
	Offset           int                 `json:"offset"`
	AttributeIDs     []int               `json:"attribute_ids"`
	AttributeKeys    []string            `json:"attribute_keys"`
	AttributeRanges  []string            `json:"attribute_ranges"`
	OfferedSince     string              `json:"offered_since"`
	ExtraParams      map[string][]string `json:"extra_params"`
}

func (s SearchConfig) Values() url.Values {
	v := url.Values{"query": {strings.TrimSpace(s.Query)}, "limit": {strconv.Itoa(s.Limit)}, "offset": {strconv.Itoa(s.Offset)}, "sortBy": {s.SortBy}, "sortOrder": {s.SortOrder}}
	if s.ParentCategoryID != nil {
		v.Set("l1CategoryId", strconv.Itoa(*s.ParentCategoryID))
	}
	if s.CategoryID != nil {
		v.Set("l2CategoryId", strconv.Itoa(*s.CategoryID))
	}
	if s.Postcode != "" {
		v.Set("postcode", strings.ToUpper(strings.ReplaceAll(s.Postcode, " ", "")))
	}
	if s.DistanceMeters != nil {
		v.Set("distanceMeters", strconv.Itoa(*s.DistanceMeters))
	}
	if s.MinPrice != nil || s.MaxPrice != nil {
		low, high := "null", "null"
		if s.MinPrice != nil {
			low = strconv.FormatInt(int64(*s.MinPrice), 10)
		}
		if s.MaxPrice != nil {
			high = strconv.FormatInt(int64(*s.MaxPrice), 10)
		}
		v.Add("attributeRanges[]", "PriceCents:"+low+":"+high)
	}
	for _, id := range s.AttributeIDs {
		v.Add("attributesById[]", strconv.Itoa(id))
	}
	for _, key := range s.AttributeKeys {
		v.Add("attributesByKey[]", key)
	}
	for _, r := range s.AttributeRanges {
		v.Add("attributeRanges[]", r)
	}
	if s.OfferedSince != "" {
		t, _ := time.Parse(time.RFC3339, s.OfferedSince)
		v.Add("attributesByKey[]", fmt.Sprintf("offeredSince:%d", t.UnixMilli()))
	}
	for key, values := range s.ExtraParams {
		for _, value := range values {
			v.Add(key, value)
		}
	}
	return v
}

func (s SearchConfig) Key() string {
	h := sha256.Sum256([]byte(s.Values().Encode()))
	return hex.EncodeToString(h[:])
}

// Empty means price-first discovery for settings saved before this feature.
func (s SearchConfig) SmartDeals() bool { return s.Discovery != "manual" }
