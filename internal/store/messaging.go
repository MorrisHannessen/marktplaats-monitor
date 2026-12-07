package store

import (
	"context"
	"strings"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/marktplaats"
)

func renderSellerMessage(template string, p marktplaats.Product) string {
	// Single pass: listing text cannot introduce additional template substitutions.
	return strings.NewReplacer("{title}", p.Title, "{price}", p.PriceLabel(), "{city}", p.City).Replace(template)
}
func (s *Store) recordSellerDraft(ctx context.Context, q *db.Queries, p marktplaats.Product, cfg config.Config, now time.Time) error {
	if cfg.Messaging.Mode != "drafts" {
		return nil
	}
	// Drafts use the same explicit price/keyword rules, irrespective of Telegram.
	if !deals.AlertMatches(cfg, p) || p.Reserved || p.PriceType != "FIXED" {
		return nil
	}
	body := renderSellerMessage(cfg.Messaging.Template, p)
	if len([]rune(body)) > 2000 {
		return nil
	}
	noNUL := strings.NewReplacer("\x00", "").Replace
	return q.InsertSellerDraft(ctx, db.InsertSellerDraftParams{WatchID: s.WatchID, ItemID: p.ID, Title: noNUL(p.Title), URL: noNUL(p.URL), Body: noNUL(body),
		CreatedAt: now, ExpiresAt: now.Add(time.Duration(cfg.Messaging.MaxAgeMinutes) * time.Minute)})
}

type SellerMessage struct {
	ID        string `json:"id"`
	WatchID   string `json:"watch_id"`
	ItemID    string `json:"item_id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Body      string `json:"body"`
	CreatedMS int64  `json:"created_ms"`
	ExpiresMS int64  `json:"expires_ms"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
}

// SellerMessages lists the 50 newest messages before the message ID before
// ("" for the newest), of one watch or of all ("").
func (s *Store) SellerMessages(ctx context.Context, watch, before string) ([]SellerMessage, error) {
	params := db.SellerMessagesParams{Now: time.Now()}
	if watch != "" {
		params.WatchID = &watch
	}
	if before != "" {
		params.Before = &before
	}
	rows, err := s.Queries.SellerMessages(ctx, params)
	if err != nil {
		return nil, err
	}
	result := make([]SellerMessage, 0, len(rows))
	for _, row := range rows {
		result = append(result, SellerMessage{ID: row.ID, WatchID: row.WatchID, ItemID: row.ItemID, Title: row.Title, URL: row.URL, Body: row.Body,
			CreatedMS: row.CreatedAt.UnixMilli(), ExpiresMS: row.ExpiresAt.UnixMilli(), State: row.State, Reason: row.Reason})
	}
	return result, nil
}
