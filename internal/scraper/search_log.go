package scraper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"marktplaats-monitor/internal/marktplaats"
)

// Keep drops listings from what a search returned. Store.WithoutSkippedSellers
// is one: it drops the sellers who objected.
type Keep func(context.Context, []marktplaats.Product) ([]marktplaats.Product, error)

// ErrKeep wraps an error of keep: the search worked, our database didn't.
var ErrKeep = errors.New("filter search results")

// SearchWithLogs reports every returned listing, before storage, deduplication or
// deal filtering, but after keep (nil keeps everything): a seller who objected
// isn't in the logs either. Only actual searches reach here; cooldown checks
// stay quiet.
func SearchWithLogs(ctx context.Context, searcher marktplaats.Searcher, cfg marktplaats.SearchConfig, logger *slog.Logger, keep Keep) (marktplaats.SearchResult, error) {
	logger = logger.With("query", cfg.Query, "sort_by", cfg.SortBy, "sort_order", cfg.SortOrder, "offset", cfg.Offset, "limit", cfg.Limit)
	started := time.Now()
	logger.InfoContext(ctx, "search started")
	result, err := searcher.Search(ctx, cfg)
	elapsed := time.Since(started).Milliseconds()
	if err != nil {
		if ctx.Err() != nil {
			logger.InfoContext(ctx, "search cancelled", "duration_ms", elapsed)
		} else {
			logger.ErrorContext(ctx, "search failed", "duration_ms", elapsed, "error", err)
		}
		return result, err
	}
	returned := len(result.Products)
	if keep != nil {
		if result.Products, err = keep(ctx, result.Products); err != nil {
			logger.ErrorContext(ctx, "search results could not be filtered", "error", err)
			return marktplaats.SearchResult{}, fmt.Errorf("%w: %w", ErrKeep, err)
		}
	}
	logger.InfoContext(ctx, "search results", "found", len(result.Products), "skipped", returned-len(result.Products), "total", result.Total, "duration_ms", elapsed)
	for i, product := range result.Products {
		// Structured string attributes escape line breaks and terminal controls.
		// Do not log raw responses, descriptions, credentials or request URLs.
		logger.InfoContext(ctx, "product found", "result", i+1, "id", product.ID, "title", product.Title, "price", product.PriceLabel())
	}
	return result, nil
}
