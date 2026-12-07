package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/products"
)

// Marktplaats sellers' personal data, as the privacy policy describes it and
// docs/LEGITIMATE-INTEREST.md weighs it: listings and sellers we haven't seen
// for ListingRetention are deleted, saved deals after SavedDealRetention; a
// seller who objects is deleted and skipped from then on. PruneListings and
// ForgetSeller delete from MongoDB, which only the migrate user may, so they
// run from commands.

// ListingRetention is how long a listing and its seller are kept after a
// search last returned them.
const ListingRetention = 90 * 24 * time.Hour

// SavedDealRetention is how long a saved deal is kept after a watch last saw
// it. The scraper saves good deals on its own (saveAssessedDeals), so this is
// a limit, not a promise to keep what someone chose to keep.
const SavedDealRetention = 365 * 24 * time.Hour

// PriceCheckRetention is how long a price check, with the listings and
// sellers in its result, is kept.
const PriceCheckRetention = 24 * time.Hour

// pruneBatch is how many listings one Postgres transaction deletes.
const pruneBatch = 500

// WithoutSkippedSellers drops the listings of sellers who objected, before
// anything about them is logged or stored. It is a scraper.Keep.
func (s *Store) WithoutSkippedSellers(ctx context.Context, found []marktplaats.Product) ([]marktplaats.Product, error) {
	ids := []int64{}
	for _, p := range found {
		if p.Seller.ID > 0 {
			ids = append(ids, p.Seller.ID)
		}
	}
	if len(ids) == 0 {
		return found, nil
	}
	skipped, err := s.Queries.SkippedSellers(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read skipped sellers: %w", err)
	}
	if len(skipped) == 0 {
		return found, nil
	}
	skip := setOf(skipped)
	return slices.DeleteFunc(slices.Clone(found), func(p marktplaats.Product) bool { return skip[p.Seller.ID] }), nil
}

// Pruned is what PruneListings deleted.
type Pruned struct {
	Listings      int64 // from MongoDB
	Sellers       int64 // from MongoDB
	WatchListings int64 // Postgres rows, with their deals and alerts
	Checks        int64 // AI checks, photo checks and message drafts
	SearchJobs    int64 // price checks older than PriceCheckRetention
	Kept          int   // old listings kept as saved deals
	Negotiations  PrunedNegotiations
}

// PruneListings deletes the listings no search has returned since
// ListingRetention before now, and what Postgres keeps about them. A saved
// deal stays until no watch has seen it for SavedDealRetention. Then it
// deletes the sellers not seen since ListingRetention, except the sellers of
// the saved deals it kept, and the price checks older than
// PriceCheckRetention. It is safe to repeat and to stop halfway.
func (s *Store) PruneListings(ctx context.Context, now time.Time) (Pruned, error) {
	var out Pruned
	before, savedBefore := now.Add(-ListingRetention), now.Add(-SavedDealRetention)
	old, err := s.Mongo.ListingIDsSeenBefore(ctx, before)
	if err != nil {
		return out, err
	}
	kept := []string{}
	for batch := range slices.Chunk(old, pruneBatch) {
		// Which saved deals stay is read in the transaction that deletes the
		// rest, so a deal saved meanwhile stays too.
		var saved, gone []string
		err := s.InTx(ctx, func(q *db.Queries) error {
			var err error
			if saved, err = q.KeptSavedAmong(ctx, db.KeptSavedAmongParams{ItemIds: batch, SavedBefore: savedBefore}); err != nil {
				return err
			}
			keep := setOf(saved)
			gone = slices.DeleteFunc(slices.Clone(batch), func(id string) bool { return keep[id] })
			rows, err := q.PruneWatchListings(ctx, db.PruneWatchListingsParams{ItemIds: batch, Before: before, SavedBefore: savedBefore})
			if err != nil {
				return err
			}
			out.WatchListings += rows
			for _, prune := range []func(context.Context, []string, time.Time) (int64, error){
				func(ctx context.Context, ids []string, before time.Time) (int64, error) {
					return q.PruneAIChecks(ctx, db.PruneAIChecksParams{ItemIds: ids, Before: before})
				},
				func(ctx context.Context, ids []string, before time.Time) (int64, error) {
					return q.PrunePhotoChecks(ctx, db.PrunePhotoChecksParams{ItemIds: ids, Before: before})
				},
				func(ctx context.Context, ids []string, before time.Time) (int64, error) {
					return q.PruneSellerMessages(ctx, db.PruneSellerMessagesParams{ItemIds: ids, Before: before})
				},
			} {
				rows, err := prune(ctx, gone, before)
				if err != nil {
					return err
				}
				out.Checks += rows
			}
			return nil
		})
		if err != nil {
			return out, fmt.Errorf("prune Postgres rows: %w", err)
		}
		kept = append(kept, saved...)
		n, err := s.Mongo.DeleteListingsSeenBefore(ctx, gone, before)
		if err != nil {
			return out, err
		}
		out.Listings += n
	}
	out.Kept = len(kept)
	// The sellers of the saved deals that stay, stay too: the deal shows who
	// sells it.
	keep, err := s.Mongo.SellerIDsOfListings(ctx, kept)
	if err != nil {
		return out, err
	}
	if out.Sellers, err = s.Mongo.DeleteSellersSeenBefore(ctx, before, keep); err != nil {
		return out, err
	}
	if out.SearchJobs, err = s.Queries.PruneSearchJobs(ctx, now.Add(-PriceCheckRetention)); err != nil {
		return out, fmt.Errorf("prune price checks: %w", err)
	}
	if out.Negotiations, err = s.PruneNegotiations(ctx, now); err != nil {
		return out, fmt.Errorf("prune negotiations: %w", err)
	}
	return out, nil
}

// Forgot is what ForgetSeller deleted, or would delete in a dry run.
type Forgot struct {
	SellerID int64
	// Name is the seller's name as it was stored, "" when we had no profile.
	Name string
	// AlreadySkipped is whether they were on the skip list before.
	AlreadySkipped bool
	Mongo          products.Forgotten
	WatchListings  int64 // Postgres rows, with their deals (saved ones too) and alerts
	Checks         int64 // AI checks, photo checks, photo fingerprints and message drafts
	PhotoMatches   int64 // other listings' photo checks that pointed at theirs
	SearchJobs     int64 // price checks whose result showed one of their listings
	Negotiations   int64 // the AI buyer's negotiations with them, or on their listings
}

// errDryRun rolls back a dry run's transaction.
var errDryRun = errors.New("dry run")

// ForgetSeller handles a seller's objection (AVG article 21): it adds them to
// the skip list first, so scrapers stop storing their listings, then deletes
// every listing of theirs and everything about those listings, saved deals
// too, the price checks that showed them, and finally their profile. Only
// the seller ID stays, in the skip list. It is safe to repeat. With dryRun it
// changes nothing and says what it would delete.
func (s *Store) ForgetSeller(ctx context.Context, sellerID int64, now time.Time, dryRun bool) (Forgot, error) {
	out := Forgot{SellerID: sellerID}
	if sellerID <= 0 {
		return out, errors.New("a seller ID is a positive number")
	}
	skipped, err := s.Queries.SkippedSellers(ctx, []int64{sellerID})
	if err != nil {
		return out, fmt.Errorf("read the skip list: %w", err)
	}
	out.AlreadySkipped = len(skipped) > 0
	if !dryRun {
		if err := s.Queries.SkipSeller(ctx, db.SkipSellerParams{SellerID: sellerID, AddedAt: now}); err != nil {
			return out, fmt.Errorf("add to the skip list: %w", err)
		}
	}
	name, err := s.Mongo.SellerName(ctx, sellerID)
	if err != nil {
		return out, err
	}
	out.Name = name
	ids, err := s.Mongo.ListingIDsOfSeller(ctx, sellerID)
	if err != nil {
		return out, err
	}
	// Listings MongoDB no longer has can still have photo fingerprints.
	photoItems, err := s.Queries.PhotoItemsOfSeller(ctx, &sellerID)
	if err != nil {
		return out, fmt.Errorf("read photo fingerprints: %w", err)
	}
	known := setOf(ids)
	for _, id := range photoItems {
		if !known[id] {
			ids = append(ids, id)
		}
	}
	err = s.InTx(ctx, func(q *db.Queries) error {
		// Takes turns with a negotiation that starts with this seller now:
		// that one either sees the skip list or is deleted below.
		if err := q.LockSeller(ctx, sellerID); err != nil {
			return err
		}
		var err error
		if out.WatchListings, err = q.ForgetWatchListings(ctx, ids); err != nil {
			return err
		}
		for _, forget := range []func(context.Context, []string) (int64, error){q.ForgetAIChecks, q.ForgetPhotoChecks, q.ForgetSellerMessages} {
			rows, err := forget(ctx, ids)
			if err != nil {
				return err
			}
			out.Checks += rows
		}
		rows, err := q.ForgetListingPhotos(ctx, db.ForgetListingPhotosParams{SellerID: &sellerID, ItemIds: ids})
		if err != nil {
			return err
		}
		out.Checks += rows
		if out.PhotoMatches, err = q.ForgetPhotoMatches(ctx, ids); err != nil {
			return err
		}
		if out.SearchJobs, err = q.ForgetSearchJobs(ctx, sellerID); err != nil {
			return err
		}
		if out.Negotiations, err = q.ForgetNegotiations(ctx, db.ForgetNegotiationsParams{SellerID: sellerID, ItemIds: ids}); err != nil {
			return err
		}
		if dryRun {
			return errDryRun
		}
		return nil
	})
	if dryRun && errors.Is(err, errDryRun) {
		out.Mongo, err = s.Mongo.CountSeller(ctx, sellerID, ids)
		return out, err
	}
	if err != nil {
		return out, fmt.Errorf("delete Postgres rows: %w", err)
	}
	if out.Mongo, err = s.Mongo.ForgetSeller(ctx, sellerID, ids); err != nil {
		return out, err
	}
	return out, nil
}

func setOf[T comparable](values []T) map[T]bool {
	set := make(map[T]bool, len(values))
	for _, v := range values {
		set[v] = true
	}
	return set
}

var (
	itemIDPattern  = regexp.MustCompile(`^[ma][0-9]+$`)
	itemInPath     = regexp.MustCompile(`^([ma][0-9]+)(-|$)`)
	errSellerInput = errors.New("give a seller ID, a seller profile link (marktplaats.nl/u/<name>/<id>), a listing link or a listing ID such as m2134567890")
)

// ResolveSeller finds the seller ID in what a seller sent along with their
// objection: the ID itself, a link to their profile, or a link to (or the ID
// of) one of their listings, whose seller is looked up in what we stored.
func (s *Store) ResolveSeller(ctx context.Context, input string) (int64, error) {
	input = strings.TrimSpace(input)
	if id, err := strconv.ParseInt(input, 10, 64); err == nil {
		if id <= 0 {
			return 0, errSellerInput
		}
		return id, nil
	}
	item := ""
	if itemIDPattern.MatchString(input) {
		item = input
	} else {
		link, err := url.Parse(input)
		if err != nil || !marktplaatsHost(link.Hostname()) {
			return 0, errSellerInput
		}
		parts := strings.Split(strings.Trim(link.Path, "/"), "/")
		// A profile: /u/<name>/<id>/
		if len(parts) >= 3 && parts[0] == "u" {
			if id, err := strconv.ParseInt(parts[2], 10, 64); err == nil && id > 0 {
				return id, nil
			}
		}
		// A listing: /v/<category>/<subcategory>/m2134567890-title
		for _, part := range parts {
			if match := itemInPath.FindStringSubmatch(part); match != nil {
				item = match[1]
			}
		}
		if item == "" {
			return 0, errSellerInput
		}
	}
	id, err := s.Mongo.SellerOfListing(ctx, item)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, products.ErrNotFound) {
		return 0, err
	}
	seller, err := s.Queries.SellerOfPhotoItem(ctx, item)
	if err == nil && seller != nil {
		return *seller, nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	return 0, fmt.Errorf("we have no listing %s, so we can't tell its seller; ask for a link to their profile", item)
}

// marktplaatsHost is whether host is marktplaats.nl or one of its subdomains,
// not a look-alike such as evilmarktplaats.nl.
func marktplaatsHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "marktplaats.nl" || strings.HasSuffix(host, ".marktplaats.nl")
}
