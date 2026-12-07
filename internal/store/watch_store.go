package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats"
)

// A watch's settings are its Config, one column per field (see the watches
// table). These functions translate between the two.

func moneyPtr(cents *int64) *marktplaats.Money {
	if cents == nil {
		return nil
	}
	m := marktplaats.Money(*cents)
	return &m
}

func centsPtr(m *marktplaats.Money) *int64 {
	if m == nil {
		return nil
	}
	cents := int64(*m)
	return &cents
}

func intPtr(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// configFromWatch is the Config stored in a watches row.
func configFromWatch(w db.Watch) (config.Config, error) {
	c := config.Config{
		Messaging: config.MessagingConfig{Mode: w.MessageMode, Template: w.MessageTemplate, MaxAgeMinutes: int(w.MessageMaxAgeMinutes)},
		Search: marktplaats.SearchConfig{
			Discovery: w.Discovery, Query: w.Query, IncludeReserved: w.IncludeReserved,
			ParentCategoryID: intPtr(w.ParentCategoryID), CategoryID: intPtr(w.CategoryID), Postcode: w.Postcode,
			DistanceMeters: intPtr(w.DistanceM), MinPrice: moneyPtr(w.MinPriceCents), MaxPrice: moneyPtr(w.MaxPriceCents),
			SortBy: w.SortBy, SortOrder: w.SortOrder, Limit: int(w.PageLimit), Offset: int(w.PageOffset),
			AttributeIDs: make([]int, 0, len(w.AttributeIds)), AttributeKeys: nonNil(w.AttributeKeys),
			AttributeRanges: nonNil(w.AttributeRanges), ExtraParams: map[string][]string{},
		},
		Monitor: config.MonitorConfig{Enabled: w.Enabled, IntervalSeconds: int(w.IntervalSeconds), NotifyExisting: w.NotifyExisting, SellerChecks: w.SellerChecks},
		Notifications: config.NotificationConfig{
			Enabled: w.AlertsEnabled, MinPrice: moneyPtr(w.AlertMinCents), MaxPrice: moneyPtr(w.AlertMaxCents),
			AllowedPriceTypes: nonNil(w.AllowedPriceTypes), IncludeKeywords: nonNil(w.IncludeKeywords),
			ExcludeKeywords: nonNil(w.ExcludeKeywords), ExcludeReserved: w.ExcludeReserved, ExcludePromoted: w.ExcludePromoted,
			NotifyOnPriceDrop: w.NotifyPriceDrop, MinPriceDrop: marktplaats.Money(w.MinPriceDropCents), MaxAlertAgeMinutes: int(w.MaxAlertAgeMinutes),
		},
	}
	for _, id := range w.AttributeIds {
		c.Search.AttributeIDs = append(c.Search.AttributeIDs, int(id))
	}
	if w.OfferedSince != nil {
		// RFC3339Nano keeps fractional seconds: the search key uses milliseconds.
		c.Search.OfferedSince = w.OfferedSince.UTC().Format(time.RFC3339Nano)
	}
	if err := json.Unmarshal(w.ExtraParams, &c.Search.ExtraParams); err != nil {
		return c, err
	}
	return c, nil
}

// watchColumns holds a Config as the watches columns expect it. Empty
// settings get the value they stand for, and missing lists become empty
// ones, because the columns are NOT NULL.
type watchColumns struct {
	db.InsertWatchParams
}

func columnsFor(c config.Config) (watchColumns, error) {
	discovery := c.Search.Discovery
	if discovery == "" {
		discovery = "deals"
	}
	mode := c.Messaging.Mode
	if mode == "" {
		mode = "off"
	}
	extra := c.Search.ExtraParams
	if extra == nil {
		extra = map[string][]string{}
	}
	params, err := json.Marshal(extra)
	if err != nil {
		return watchColumns{}, err
	}
	ids := make([]int32, 0, len(c.Search.AttributeIDs))
	for _, id := range c.Search.AttributeIDs {
		ids = append(ids, int32(id))
	}
	var offered *time.Time
	if c.Search.OfferedSince != "" {
		t, err := time.Parse(time.RFC3339, c.Search.OfferedSince)
		if err != nil {
			return watchColumns{}, err
		}
		offered = &t
	}
	return watchColumns{db.InsertWatchParams{
		Discovery: discovery, Query: c.Search.Query, IncludeReserved: c.Search.IncludeReserved,
		ParentCategoryID: int32Ptr(c.Search.ParentCategoryID), CategoryID: int32Ptr(c.Search.CategoryID),
		Postcode: c.Search.Postcode, DistanceM: int32Ptr(c.Search.DistanceMeters),
		MinPriceCents: centsPtr(c.Search.MinPrice), MaxPriceCents: centsPtr(c.Search.MaxPrice),
		SortBy: c.Search.SortBy, SortOrder: c.Search.SortOrder, PageLimit: int32(c.Search.Limit), PageOffset: int32(c.Search.Offset),
		AttributeIds: ids, AttributeKeys: nonNil(c.Search.AttributeKeys), AttributeRanges: nonNil(c.Search.AttributeRanges),
		OfferedSince: offered, ExtraParams: params,
		Enabled: c.Monitor.Enabled, IntervalSeconds: int32(c.Monitor.IntervalSeconds), NotifyExisting: c.Monitor.NotifyExisting,
		SellerChecks:  c.Monitor.SellerChecks,
		AlertsEnabled: c.Notifications.Enabled, AlertMinCents: centsPtr(c.Notifications.MinPrice), AlertMaxCents: centsPtr(c.Notifications.MaxPrice),
		AllowedPriceTypes: nonNil(c.Notifications.AllowedPriceTypes), IncludeKeywords: nonNil(c.Notifications.IncludeKeywords),
		ExcludeKeywords: nonNil(c.Notifications.ExcludeKeywords), ExcludeReserved: c.Notifications.ExcludeReserved,
		ExcludePromoted: c.Notifications.ExcludePromoted, NotifyPriceDrop: c.Notifications.NotifyOnPriceDrop,
		MinPriceDropCents: int64(c.Notifications.MinPriceDrop), MaxAlertAgeMinutes: int32(c.Notifications.MaxAlertAgeMinutes),
		MessageMode: mode, MessageTemplate: c.Messaging.Template, MessageMaxAgeMinutes: int32(c.Messaging.MaxAgeMinutes),
	}}, nil
}

func (w watchColumns) update(id string, revision int64) db.UpdateWatchSettingsParams {
	p := w.InsertWatchParams
	return db.UpdateWatchSettingsParams{
		ID: id, Revision: revision,
		Discovery: p.Discovery, Query: p.Query, IncludeReserved: p.IncludeReserved, ParentCategoryID: p.ParentCategoryID,
		CategoryID: p.CategoryID, Postcode: p.Postcode, DistanceM: p.DistanceM, MinPriceCents: p.MinPriceCents,
		MaxPriceCents: p.MaxPriceCents, SortBy: p.SortBy, SortOrder: p.SortOrder, PageLimit: p.PageLimit, PageOffset: p.PageOffset,
		AttributeIds: p.AttributeIds, AttributeKeys: p.AttributeKeys, AttributeRanges: p.AttributeRanges,
		OfferedSince: p.OfferedSince, ExtraParams: p.ExtraParams,
		Enabled: p.Enabled, IntervalSeconds: p.IntervalSeconds, NotifyExisting: p.NotifyExisting, SellerChecks: p.SellerChecks,
		AlertsEnabled: p.AlertsEnabled, AlertMinCents: p.AlertMinCents, AlertMaxCents: p.AlertMaxCents,
		AllowedPriceTypes: p.AllowedPriceTypes, IncludeKeywords: p.IncludeKeywords, ExcludeKeywords: p.ExcludeKeywords,
		ExcludeReserved: p.ExcludeReserved, ExcludePromoted: p.ExcludePromoted, NotifyPriceDrop: p.NotifyPriceDrop,
		MinPriceDropCents: p.MinPriceDropCents, MaxAlertAgeMinutes: p.MaxAlertAgeMinutes,
		MessageMode: p.MessageMode, MessageTemplate: p.MessageTemplate, MessageMaxAgeMinutes: p.MessageMaxAgeMinutes,
	}
}

// UserParam is the user_id column of an account. The column is nullable until
// make-admin has claimed the old owner login's rows, so sqlc's type for it is a
// pointer; an empty user is no valid UUID, so the query fails instead of finding
// those rows.
func UserParam(user string) *string { return &user }

// CreateWatch stores a new watch for user and returns its ID.
func (s *Store) CreateWatch(ctx context.Context, q *db.Queries, cfg config.Config, user string) (string, error) {
	columns, err := columnsFor(cfg)
	if err != nil {
		return "", err
	}
	columns.UserID = UserParam(user)
	return q.InsertWatch(ctx, columns.InsertWatchParams)
}

func (s *Store) loadWatch(ctx context.Context) (db.Watch, bool, error) {
	if s.WatchID == "" {
		return db.Watch{}, false, nil
	}
	w, err := s.Queries.GetWatch(ctx, s.WatchID)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, false, nil
	}
	return w, err == nil, err
}

func (s *Store) LoadSettings(fallback config.Config) (config.Config, int64, error) {
	w, found, err := s.loadWatch(context.Background())
	if err != nil || !found {
		return fallback, 0, err
	}
	cfg, err := configFromWatch(w)
	if err != nil {
		return fallback, 0, err
	}
	if cfg, err = withDealRules(context.Background(), s.Queries, cfg); err != nil {
		return fallback, 0, err
	}
	return cfg, w.Revision, cfg.Validate()
}

// ArchiveWatch archives the watch at revision, cancels its pending alerts and
// drafts, and reports ErrConflict when the revision is not current.
func (s *Store) ArchiveWatch(ctx context.Context, revision int64) error {
	return s.InTx(ctx, func(q *db.Queries) error { return s.ArchiveWatchWith(ctx, q, revision) })
}

// ArchiveWatchWith is ArchiveWatch in the transaction of q: a swap (#15)
// archives one watch and creates or restores another in one step.
func (s *Store) ArchiveWatchWith(ctx context.Context, q *db.Queries, revision int64) error {
	n, err := q.ArchiveWatch(ctx, db.ArchiveWatchParams{ID: s.WatchID, Revision: revision})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	if err = q.CancelPendingAlerts(ctx, db.CancelPendingAlertsParams{WatchID: s.WatchID, FinishedAt: timePtr(time.Now())}); err != nil {
		return err
	}
	return q.CancelWatchDrafts(ctx, db.CancelWatchDraftsParams{WatchID: s.WatchID, Reason: "Product archived"})
}

func (s *Store) RestoreWatch(ctx context.Context, revision int64) error {
	return s.RestoreWatchWith(ctx, s.Queries, revision)
}

// RestoreWatchWith is RestoreWatch in the transaction of q.
func (s *Store) RestoreWatchWith(ctx context.Context, q *db.Queries, revision int64) error {
	n, err := q.RestoreWatch(ctx, db.RestoreWatchParams{ID: s.WatchID, Revision: revision})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// WatchOwner returns the account of a watch and whether it is archived; found
// is false when there is no such watch. A watch make-admin has not claimed yet
// has no account: user is "", which is nobody's ID.
func (s *Store) WatchOwner(ctx context.Context, id string) (user string, archived, found bool, err error) {
	row, err := s.Queries.WatchOwner(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	if row.UserID != nil {
		user = *row.UserID
	}
	return user, row.Archived, true, nil
}

// WatchSettings is a watch's ID, settings and revision.
type WatchSettings struct {
	ID       string
	Config   config.Config
	Revision int64
}

// UserWatches returns the settings of user's watches that are not archived,
// oldest first.
func (s *Store) UserWatches(ctx context.Context, user string) ([]WatchSettings, error) {
	rows, err := s.Queries.UserWatches(ctx, UserParam(user))
	if err != nil {
		return nil, err
	}
	rules, _, err := currentDealRules(ctx, s.Queries)
	if err != nil {
		return nil, err
	}
	out := make([]WatchSettings, 0, len(rows))
	for _, w := range rows {
		cfg, err := configFromWatch(w)
		if err != nil {
			return nil, err
		}
		cfg.Rules = rules
		out = append(out, WatchSettings{ID: w.ID, Config: cfg, Revision: w.Revision})
	}
	return out, nil
}

func (s *Store) CountUserWatches(ctx context.Context, user string) (int, error) {
	n, err := s.Queries.CountUserWatches(ctx, UserParam(user))
	return int(n), err
}

func (s *Store) WatchIsActive(ctx context.Context, id string) (bool, error) {
	return s.Queries.WatchIsActive(ctx, id)
}
