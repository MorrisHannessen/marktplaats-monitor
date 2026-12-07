package scraper

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"marktplaats-monitor/internal/deals"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

// checkSellers runs the bounded checks before alerts are sent (the web app
// waits while a scraper holds the watch), so an alert for a fresh listing can
// already carry its scam risk. Photo fingerprints are taken
// with the listing check. AI checks run last and in parallel; a refused
// Marktplaats request stops further page requests but not the AI checks.
func (r *Runner) checkSellers(ctx context.Context, logger *slog.Logger) {
	if r.Inspector == nil || !r.Config.Monitor.SellerChecks {
		return
	}
	now := r.now()
	// While the AI can't check (no key, paused, no budget left), listings that
	// only wait for its verdict take no seller-check slot, and no photos are
	// fetched for it.
	ai := r.Judge != nil && r.Judge.Usable(ctx)
	candidates, err := r.Store.SellerCheckCandidates(ctx, r.Config, now, ai)
	if err != nil {
		logger.ErrorContext(ctx, "seller check candidates", "error", err)
		return
	}
	for _, p := range candidates {
		if !r.inspect(ctx, logger, p, now) {
			break
		}
	}
	if ai && len(candidates) > 0 && ctx.Err() == nil {
		r.judgeScams(ctx, logger, candidates, now)
	}
}

// inspect fetches a missing listing check (with photo fingerprints) and seller
// check. It returns false when no further requests should be made this cycle.
func (r *Runner) inspect(ctx context.Context, logger *slog.Logger, p marktplaats.Product, now time.Time) bool {
	listing, seller, _, err := r.Store.Checks(ctx, p)
	if err != nil {
		logger.ErrorContext(ctx, "load seller checks", "error", err)
		return false
	}
	if listing == nil {
		check, err := r.Inspector.CheckListing(ctx, p)
		if err != nil {
			logger.InfoContext(ctx, "listing check skipped", "item_id", p.ID, "reason", err.Error())
			// A removed listing, or a page that failed too often, still gets a
			// seller check; any other failure paused page requests, and the
			// page is tried again after the pause.
			if !errors.Is(err, marktplaats.ErrListingUnreadable) || ctx.Err() != nil {
				return false
			}
			check = marktplaats.ListingCheck{CheckedMS: now.UnixMilli()}
		}
		if err := r.fingerprintPhotos(ctx, logger, p, &check, now); err != nil {
			if ctx.Err() == nil {
				logger.ErrorContext(ctx, "match photos", "error", err)
			}
			return false
		}
		if err := r.Store.SaveListingCheck(ctx, p, check); err != nil {
			logger.ErrorContext(ctx, "save listing check", "error", err)
			return false
		}
	}
	if p.Seller.ID > 0 && (seller == nil || now.Sub(time.UnixMilli(seller.CheckedMS)) > marktplaats.SellerCheckTTL) {
		check, err := r.Inspector.CheckSeller(ctx, p.Seller.ID)
		if err != nil {
			logger.InfoContext(ctx, "seller check skipped", "seller_id", p.Seller.ID, "reason", err.Error())
			return false
		}
		if err := r.Store.SaveSellerCheck(ctx, p.Seller.ID, check); err != nil {
			logger.ErrorContext(ctx, "save seller check", "error", err)
			return false
		}
	}
	return true
}

func listingPhotos(p marktplaats.Product, listing *marktplaats.ListingCheck) []string {
	if listing != nil && len(listing.ImageURLs) > 0 {
		return listing.ImageURLs
	}
	if p.ImageURL != "" {
		return []string{p.ImageURL}
	}
	return nil
}

func (r *Runner) fingerprintPhotos(ctx context.Context, logger *slog.Logger, p marktplaats.Product, check *marktplaats.ListingCheck, now time.Time) error {
	urls := listingPhotos(p, check)
	hashes := []uint64{}
	for _, link := range urls[:min(len(urls), scam.PhotosPerListing)] {
		b, err := r.Inspector.Photo(ctx, link, marktplaats.PhotoHashSize)
		if ctx.Err() != nil {
			// Stopping: do not save the listing with fewer photos checked.
			return ctx.Err()
		}
		if err != nil {
			logger.InfoContext(ctx, "photo skipped", "item_id", p.ID, "reason", err.Error())
			continue
		}
		if hash, ok := scam.HashPhoto(b); ok {
			hashes = append(hashes, hash)
		}
	}
	matches, err := r.Store.MatchPhotos(ctx, p, hashes, now)
	check.PhotosChecked, check.PhotoMatches = len(hashes), matches
	return err
}

type judgedListing struct {
	product marktplaats.Product
	check   scam.AICheck
}

func (r *Runner) judgeScams(ctx context.Context, logger *slog.Logger, products []marktplaats.Product, now time.Time) {
	list, _, err := r.Store.LoadDeals(ctx, r.Store.Queries, r.Config, now)
	if err != nil {
		logger.ErrorContext(ctx, "load comparables", "error", err)
		return
	}
	deals.AssessDeals(list, r.Config, now, i18n.Default) // for the medians and comparables only
	results := make(chan judgedListing, len(products))
	var wg sync.WaitGroup
	for _, p := range products {
		listing, seller, ai, err := r.Store.Checks(ctx, p)
		if err != nil {
			logger.ErrorContext(ctx, "load seller checks", "error", err)
			break
		}
		complete := listing != nil && (p.Seller.ID <= 0 || seller != nil)
		if !scam.NeedsAICheck(p, ai, complete) {
			continue
		}
		// A listing whose last answer couldn't be used waits, and a check of
		// this round may have paused the AI meanwhile.
		if r.Judge.Waiting(p) {
			continue
		}
		if !r.Judge.Usable(ctx) {
			break
		}
		median, comparables := comparablesFor(p, list)
		photos := [][]byte{}
		for _, link := range listingPhotos(p, listing) {
			if len(photos) == scam.PhotoAIImages {
				break
			}
			if b, err := r.Inspector.Photo(ctx, link, scam.PhotoAISize); err == nil {
				if b, ok := scam.JpegOnly(b); ok {
					photos = append(photos, b)
				}
			}
		}
		c := scam.BuildScamCase(p, listing, seller, scam.AssessScam(p, listing, seller, nil, median, i18n.EN), median, comparables, photos)
		wg.Add(1)
		go func() {
			defer wg.Done()
			check, err := r.Judge.JudgeScam(ctx, c)
			if err != nil {
				logger.InfoContext(ctx, "AI check skipped", "item_id", p.ID, "reason", err.Error())
				return
			}
			check.PriceCents, check.Complete = p.PriceCents, complete
			results <- judgedListing{p, check}
		}()
	}
	wg.Wait()
	close(results)
	for result := range results {
		logger.InfoContext(ctx, "AI check", "item_id", result.product.ID, "scam_percent", result.check.Percent, "verdict", result.check.Verdict)
		// Each verdict is paid for: one that doesn't save doesn't drop the others.
		if err := r.Store.SaveAICheck(ctx, result.product, result.check); err != nil {
			logger.ErrorContext(ctx, "save AI check", "item_id", result.product.ID, "error", err)
		}
	}
}

// comparablesFor returns the listing's median and the other fresh fixed-price
// listings it is compared with: its comparison group when the product was
// recognised, otherwise every eligible listing of the same search.
func comparablesFor(p marktplaats.Product, list []deals.Deal) (*int64, []marktplaats.Product) {
	var median *int64
	group := ""
	for _, d := range list {
		if d.Product.ID == p.ID {
			median, group = d.MedianCents, d.Facts.Comparison
		}
	}
	out := []marktplaats.Product{}
	for _, d := range list {
		if d.Product.ID == p.ID || d.Stale || !d.Facts.Eligible || d.Bid != nil || d.Product.PriceCents == nil {
			continue
		}
		if group == "" || d.Facts.Comparison == group {
			out = append(out, d.Product)
		}
	}
	return median, out
}
