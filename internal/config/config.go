package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

type MonitorConfig struct {
	Enabled         bool `json:"enabled"`
	IntervalSeconds int  `json:"interval_seconds"`
	NotifyExisting  bool `json:"notify_existing_on_first_run"`
	// A few cached seller-profile and listing-page requests per check, used
	// only for scam warnings. Older settings without this field keep it on.
	SellerChecks bool `json:"seller_checks"`
}

type NotificationConfig struct {
	Enabled            bool               `json:"enabled"`
	MinPrice           *marktplaats.Money `json:"min_price_eur"`
	MaxPrice           *marktplaats.Money `json:"max_price_eur"`
	AllowedPriceTypes  []string           `json:"allowed_price_types"`
	IncludeKeywords    []string           `json:"include_keywords"`
	ExcludeKeywords    []string           `json:"exclude_keywords"`
	ExcludeReserved    bool               `json:"exclude_reserved"`
	ExcludePromoted    bool               `json:"exclude_promoted"`
	NotifyOnPriceDrop  bool               `json:"notify_on_price_drop"`
	MinPriceDrop       marktplaats.Money  `json:"min_price_drop_eur"`
	MaxAlertAgeMinutes int                `json:"max_alert_age_minutes"`
}

type Config struct {
	Messaging     MessagingConfig          `json:"messaging"`
	Search        marktplaats.SearchConfig `json:"search"`
	Monitor       MonitorConfig            `json:"monitor"`
	Notifications NotificationConfig       `json:"notifications"`
	// Rules are the deal rules every product follows (DealRules); the store
	// fills them in, they are no setting of the product.
	Rules DealRules `json:"-"`
}

// CheckEverySeconds is how often every product is checked: every 5 minutes.
// It is no setting: the web app saves every product with it.
const CheckEverySeconds = 300

func DefaultConfig() Config {
	return Config{
		Messaging: DefaultMessaging(),
		Search: marktplaats.SearchConfig{Discovery: "deals", Query: "ps5", IncludeReserved: true, SortBy: "SORT_INDEX", SortOrder: "DECREASING", Limit: 50,
			AttributeIDs: []int{}, AttributeKeys: []string{}, AttributeRanges: []string{}, ExtraParams: map[string][]string{}},
		Monitor: MonitorConfig{IntervalSeconds: CheckEverySeconds, SellerChecks: true},
		Notifications: NotificationConfig{AllowedPriceTypes: []string{"FIXED"}, IncludeKeywords: []string{},
			ExcludeKeywords: []string{}, ExcludeReserved: true, MinPriceDrop: 500, MaxAlertAgeMinutes: 60},
	}
}

func LoadConfig(path string) (Config, error) {
	c := DefaultConfig()
	f, err := os.Open(path)
	if err != nil {
		return c, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return c, err
	}
	return DecodeConfig(b)
}

func DecodeConfig(b []byte) (Config, error) {
	c, err := decode(b)
	if err != nil {
		return c, err
	}
	return c, c.Validate()
}

// DecodeProduct decodes a product's settings sent by the web app. How often is
// no setting: whatever the client sends, the product is checked every 5 minutes.
func DecodeProduct(b []byte) (Config, error) {
	c, err := decode(b)
	if err != nil {
		return c, err
	}
	c.Monitor.IntervalSeconds = CheckEverySeconds
	return c, c.Validate()
}

func decode(b []byte) (Config, error) {
	c := DefaultConfig()
	if len(b) > 65536 {
		return c, i18n.E("config.too_large")
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(b, &object) != nil || object == nil {
		return c, i18n.E("config.not_object")
	}
	for _, name := range []string{"search", "monitor", "notifications"} {
		if value, ok := object[name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return c, i18n.E("config.null_section", name)
		}
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		// A euro amount says what is wrong itself (marktplaats.Money).
		if _, ok := errors.AsType[*i18n.Error](err); ok {
			return c, err
		}
		return c, i18n.E("config.invalid", err.Error())
	}
	if d.Decode(new(any)) != io.EOF {
		return c, i18n.E("config.not_object")
	}
	return c, nil
}

func (c Config) Validate() error {
	if err := c.Messaging.Validate(); err != nil {
		return err
	}
	if c.Messaging.Mode == "drafts" && c.Search.SmartDeals() && c.Notifications.MaxPrice == nil {
		return i18n.E("config.drafts_need_max_price")
	}
	s := c.Search
	if !Contains([]string{"", "deals", "manual"}, s.Discovery) {
		return i18n.E("config.discovery_invalid")
	}
	if s.SmartDeals() && c.Notifications.Enabled && c.Notifications.MaxPrice == nil {
		return i18n.E("config.alert_needs_max_price")
	}
	if strings.TrimSpace(s.Query) == "" || len(s.Query) > 300 {
		return i18n.E("config.query_length")
	}
	if s.Limit < 1 || s.Limit > 100 || s.Offset < 0 || s.Offset > 5000 {
		return i18n.E("config.limit_offset")
	}
	for _, id := range []*int{s.ParentCategoryID, s.CategoryID} {
		if id != nil && (*id <= 0 || *id > math.MaxInt32) {
			return i18n.E("config.category_invalid")
		}
	}
	if s.CategoryID != nil && s.ParentCategoryID == nil {
		return i18n.E("config.category_needs_parent")
	}
	if s.Postcode != "" && !regexp.MustCompile(`(?i)^\d{4}\s?[a-z]{2}$`).MatchString(s.Postcode) {
		return i18n.E("config.postcode_invalid")
	}
	if s.DistanceMeters != nil && (*s.DistanceMeters <= 0 || *s.DistanceMeters > math.MaxInt32 || s.Postcode == "") {
		return i18n.E("config.distance_invalid")
	}
	if !Contains([]string{"SORT_INDEX", "OPTIMIZED", "PRICE", "LOCATION"}, s.SortBy) {
		return i18n.E("config.sort_invalid")
	}
	if !Contains([]string{"INCREASING", "DECREASING"}, s.SortOrder) {
		return i18n.E("config.sort_order_invalid")
	}
	if s.SortBy == "LOCATION" && s.Postcode == "" {
		return i18n.E("config.location_needs_postcode")
	}
	for _, pair := range [][2]*marktplaats.Money{{s.MinPrice, s.MaxPrice}, {c.Notifications.MinPrice, c.Notifications.MaxPrice}} {
		if pair[0] != nil && pair[1] != nil && *pair[0] > *pair[1] {
			return i18n.E("config.min_above_max")
		}
	}
	if c.Monitor.IntervalSeconds < 60 || c.Monitor.IntervalSeconds > 86400 {
		return i18n.E("config.interval_invalid")
	}
	if c.Notifications.MaxAlertAgeMinutes < 1 || c.Notifications.MaxAlertAgeMinutes > 10080 {
		return i18n.E("config.alert_age_invalid")
	}
	if len(c.Notifications.AllowedPriceTypes) == 0 {
		return i18n.E("config.price_types_empty")
	}
	for _, kind := range c.Notifications.AllowedPriceTypes {
		if !Contains([]string{"FIXED", "MIN_BID"}, kind) {
			return i18n.E("config.price_types_invalid")
		}
	}
	for _, keyword := range append(append([]string{}, c.Notifications.IncludeKeywords...), c.Notifications.ExcludeKeywords...) {
		if strings.TrimSpace(keyword) == "" {
			return i18n.E("config.keyword_empty")
		}
	}
	if s.OfferedSince != "" {
		if _, err := time.Parse(time.RFC3339, s.OfferedSince); err != nil {
			return i18n.E("config.offered_since_invalid")
		}
	}
	for _, id := range s.AttributeIDs {
		if id <= 0 || id > math.MaxInt32 {
			return i18n.E("config.attribute_ids_invalid")
		}
	}
	// Postgres text columns cannot hold NUL; check every text setting at once.
	if strings.ContainsRune(fmt.Sprint(c), 0) {
		return i18n.E("config.nul")
	}
	for _, r := range s.AttributeRanges {
		if strings.HasPrefix(r, "PriceCents:") {
			return i18n.E("config.price_cents_range")
		}
	}
	for _, key := range s.AttributeKeys {
		if strings.HasPrefix(key, "offeredSince:") && s.OfferedSince != "" {
			return i18n.E("config.offered_since_conflict")
		}
	}
	reserved := map[string]bool{}
	for _, key := range []string{"query", "l1CategoryId", "l2CategoryId", "postcode", "distanceMeters", "limit", "offset", "sortBy", "sortOrder", "attributesById[]", "attributesByKey[]", "attributeRanges[]"} {
		reserved[key] = true
	}
	if len(s.ExtraParams) > 30 {
		return i18n.E("config.extra_params_too_many")
	}
	for key, values := range s.ExtraParams {
		if reserved[key] {
			return i18n.E("config.extra_params_reserved", key)
		}
		if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.\[\]-]{0,79}$`).MatchString(key) || len(values) > 20 {
			return i18n.E("config.extra_params_invalid")
		}
		for _, value := range values {
			if len(value) > 500 {
				return i18n.E("config.extra_params_long")
			}
		}
	}
	return nil
}

func Contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func PrettyJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(bytes.TrimSpace(b), '\n')
}
