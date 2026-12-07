package scraper

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
	"marktplaats-monitor/internal/testkit"
)

func scamProduct(description string) marktplaats.Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}

type fakeInspector struct {
	listings, sellers, photos int
	listing                   marktplaats.ListingCheck
	seller                    marktplaats.SellerCheck
	photo                     map[string][]byte // keyed by URL without the size rule
	listingErr                error
}

func (f *fakeInspector) Photo(_ context.Context, link, _ string) ([]byte, error) {
	f.photos++
	if b, ok := f.photo[strings.Split(link, "?")[0]]; ok {
		return b, nil
	}
	return nil, errors.New("photo HTTP 404")
}

func (f *fakeInspector) CheckListing(context.Context, marktplaats.Product) (marktplaats.ListingCheck, error) {
	f.listings++
	return f.listing, f.listingErr
}
func (f *fakeInspector) CheckSeller(context.Context, int64) (marktplaats.SellerCheck, error) {
	f.sellers++
	return f.seller, nil
}

func TestCycleChecksSellerAndWarnsInAlert(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	zero := 0
	p := scamProduct("Werkt prima")
	p.Delivery, p.PriceCents = "Verzenden", ptr(int64(22000))
	inspector := &fakeInspector{listing: marktplaats.ListingCheck{ActiveYears: &zero, Images: 1, CheckedMS: now.UnixMilli()}, seller: marktplaats.SellerCheck{CheckedMS: now.UnixMilli()}}
	n := &fakeNotifier{}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: &fakeSearcher{Products: []marktplaats.Product{p}}, Inspector: inspector, Now: func() time.Time { return now }}
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	sendAlerts(t, s, c, n, now)
	if inspector.listings != 1 || inspector.sellers != 1 {
		t.Fatalf("%+v", inspector)
	}
	// The account is Dutch, so is its alert.
	if n.Calls != 1 || !strings.Contains(n.Messages[0], "🔴 <b>Verdacht · ") || !strings.Contains(n.Messages[0], "<i>alleen regels</i>") || !strings.Contains(n.Messages[0], "• account jonger dan 1 jaar\n") {
		t.Fatal("alert missing scam warning", n.Messages)
	}
	view := mustDeals(t, s, c, now, "saved")
	if len(view.Items) != 1 || view.Items[0].Scam.Level != "likely" || !view.Items[0].Scam.Seller.Checked {
		t.Fatalf("%+v", view.Items)
	}
	// Cached checks are reused on the next cycle.
	now = now.Add(10 * time.Minute)
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	if inspector.listings != 1 || inspector.sellers != 1 {
		t.Fatal("cached checks fetched again")
	}
}

func TestSellerChecksCanBeTurnedOff(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Monitor.SellerChecks = false
	inspector := &fakeInspector{}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: &fakeSearcher{Products: []marktplaats.Product{scamProduct("Werkt prima")}}, Inspector: inspector, Now: func() time.Time { return now }}
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	if inspector.listings+inspector.sellers != 0 {
		t.Fatal("seller check made while turned off")
	}
	old, err := config.DecodeConfig([]byte(`{"monitor":{"enabled":false,"interval_seconds":300,"notify_existing_on_first_run":false}}`))
	if err != nil || !old.Monitor.SellerChecks {
		t.Fatal("older settings did not keep seller checks on", err)
	}
}

// testPhoto draws smooth waves that look the same at any size; the seed
// changes the picture.
func testPhoto(t *testing.T, seed, width, height, quality int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	s := float64(seed)
	for y := range height {
		for x := range width {
			fx, fy := float64(x)/float64(width), float64(y)/float64(height)
			v := uint8(128 + 60*math.Sin(fx*(5+s)+s) + 60*math.Cos(fy*(3+s/2)*fx+s*2))
			img.Set(x, y, color.RGBA{v, uint8(255 - int(v)), uint8(v / 2), 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type fakeJudge struct {
	mu     sync.Mutex
	cases  []scam.ScamCase
	check  scam.AICheck
	paused bool // not Usable: paused, out of budget, or an unpriced model
	// usable, when above 0, is how many more times Usable says yes; then the
	// AI pauses, as when a check of the round paused it.
	usable  int
	waiting map[string]bool // listings that wait after an unusable answer
}

func (f *fakeJudge) Ready(context.Context) bool { return true }

func (f *fakeJudge) Waiting(p marktplaats.Product) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.waiting[p.ID]
}

func (f *fakeJudge) Usable(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.usable > 0 {
		if f.usable--; f.usable == 0 {
			f.paused = true
		}
		return true
	}
	return !f.paused
}

func (f *fakeJudge) JudgeScam(_ context.Context, c scam.ScamCase) (scam.AICheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cases = append(f.cases, c)
	return f.check, nil
}

func TestCycleMatchesPhotosAndSendsAIScore(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Notifications.Enabled = true
	c.Monitor.NotifyExisting = true
	// An English account gets English alerts.
	if err := s.SetLanguage(context.Background(), testkit.Admin(t, s.DB), i18n.EN); err != nil {
		t.Fatal(err)
	}
	years := 0
	photo := testPhoto(t, 5, 147, 196, 85)
	const image = "https://images.marktplaats.com/api/v1/l/images/same"
	first := scamProduct("Werkt prima")
	first.ID, first.URL, first.Seller, first.ImageURL = "m1", "https://www.marktplaats.nl/v/m1", marktplaats.Seller{ID: 1, Name: "Eerste"}, image+"?rule=ecg_mp_eps$_82.jpg"
	first.PriceCents = ptr(int64(22000))
	inspector := &fakeInspector{listing: marktplaats.ListingCheck{ActiveYears: &years, Images: 1, CheckedMS: now.UnixMilli()}, seller: marktplaats.SellerCheck{CheckedMS: now.UnixMilli()}, photo: map[string][]byte{image: photo}}
	judge := &fakeJudge{check: scam.AICheck{Percent: 85, Verdict: "likely_scam", Summary: "Photo reused from another seller.", Reasons: []string{"reused photo"}, OddDetails: []string{}}}
	n := &fakeNotifier{}
	searcher := &fakeSearcher{Products: []marktplaats.Product{first}}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: searcher, Inspector: inspector, Judge: judge, Now: func() time.Time { return now }}
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	sendAlerts(t, s, c, n, now)
	second := first
	second.ID, second.URL, second.Seller = "m2", "https://www.marktplaats.nl/v/m2", marktplaats.Seller{ID: 2, Name: "Tweede"}
	searcher.Products = []marktplaats.Product{first, second}
	now = now.Add(10 * time.Minute)
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	sendAlerts(t, s, c, n, now)
	if len(judge.cases) != 2 || len(n.Messages) != 2 {
		t.Fatalf("%d judged, messages %q", len(judge.cases), n.Messages)
	}
	c2 := judge.cases[1]
	if len(c2.PhotoMatches) != 1 || c2.PhotoMatches[0].Seller != "Eerste" || len(c2.Photos) != 1 || c2.Listing.Title != second.Title || c2.Comparables.Count != 1 {
		t.Fatalf("%+v", c2)
	}
	if !strings.Contains(n.Messages[1], "🔴 <b>Likely scam · 85%</b> · <i>AI</i>") || !strings.Contains(n.Messages[1], "🤖 Photo reused from another seller.") || !strings.Contains(n.Messages[1], "• photo used by another seller") {
		t.Fatal(n.Messages[1])
	}
	view := mustDeals(t, s, c, now, "saved")
	for _, d := range view.Items {
		if d.Scam.AI == nil || d.Scam.Percent != 85 {
			t.Fatalf("%+v", d.Scam)
		}
	}
	now = now.Add(10 * time.Minute)
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	if len(judge.cases) != 2 {
		t.Fatal("cached AI verdict judged again")
	}
}

// While the AI can't check (a pause until midnight, no budget left), a cycle
// fetches no photos for it and keeps no seller-check slot for listings that only
// wait for its verdict. Once it can, the waiting listing is judged.
func TestPausedAIFetchesNoPhotos(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Monitor.NotifyExisting = true
	years := 0
	photo := testPhoto(t, 5, 147, 196, 85)
	const image = "https://images.marktplaats.com/api/v1/l/images/paused"
	p := scamProduct("Werkt prima")
	p.ID, p.URL, p.Seller, p.ImageURL = "m1", "https://www.marktplaats.nl/v/m1", marktplaats.Seller{ID: 1, Name: "Eerste"}, image+"?rule=ecg_mp_eps$_82.jpg"
	p.PriceCents = ptr(int64(22000))
	inspector := &fakeInspector{listing: marktplaats.ListingCheck{ActiveYears: &years, Images: 1, CheckedMS: now.UnixMilli()}, seller: marktplaats.SellerCheck{CheckedMS: now.UnixMilli()}, photo: map[string][]byte{image: photo}}
	judge := &fakeJudge{paused: true, check: scam.AICheck{Percent: 5, Verdict: "looks_normal", Reasons: []string{}, OddDetails: []string{}}}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: &fakeSearcher{Products: []marktplaats.Product{p}}, Inspector: inspector, Judge: judge, Now: func() time.Time { return now }}
	// The first cycle checks the listing and seller, with the photo fingerprint.
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	fingerprints := inspector.photos
	if inspector.listings != 1 || inspector.sellers != 1 || len(judge.cases) != 0 {
		t.Fatalf("%+v, %d judged", inspector, len(judge.cases))
	}
	for range 3 {
		now = now.Add(10 * time.Minute)
		if _, err := cycle(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
	}
	if inspector.photos != fingerprints || len(judge.cases) != 0 {
		t.Fatalf("paused AI: %d photo requests after the fingerprints, %d judged", inspector.photos-fingerprints, len(judge.cases))
	}
	judge.paused = false
	now = now.Add(10 * time.Minute)
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	if inspector.photos != fingerprints+1 || len(judge.cases) != 1 {
		t.Fatalf("usable AI: %d photo requests, %d judged", inspector.photos-fingerprints, len(judge.cases))
	}
}

// The AI can stop during a round (another listing's check paused it): the
// listings after that get no photos fetched and no check. A listing that waits
// after an unusable answer is skipped, and the others go on.
func TestAIStopsMidRoundAndListingsWait(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	c.Monitor.NotifyExisting = true
	years := 0
	photos := map[string][]byte{}
	products := []marktplaats.Product{}
	for i, id := range []string{"m1", "m2", "m3"} {
		image := "https://images.marktplaats.com/api/v1/l/images/" + id
		photos[image] = testPhoto(t, 5+i, 147, 196, 85)
		p := scamProduct("Werkt prima")
		p.ID, p.URL, p.Seller, p.ImageURL = id, "https://www.marktplaats.nl/v/"+id, marktplaats.Seller{ID: int64(i + 1), Name: id}, image+"?rule=ecg_mp_eps$_82.jpg"
		p.PriceCents = ptr(int64(22000))
		products = append(products, p)
	}
	inspector := &fakeInspector{listing: marktplaats.ListingCheck{ActiveYears: &years, Images: 1, CheckedMS: now.UnixMilli()}, seller: marktplaats.SellerCheck{CheckedMS: now.UnixMilli()}, photo: photos}
	judge := &fakeJudge{paused: true, check: scam.AICheck{Percent: 5, Verdict: "looks_normal", Reasons: []string{}, OddDetails: []string{}}}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: &fakeSearcher{Products: products}, Inspector: inspector, Judge: judge, Now: func() time.Time { return now }}
	// The listing and seller checks first, with the fingerprints.
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	fingerprints := inspector.photos
	// m1 waits; the AI says yes twice: for the round and for one listing,
	// then a check of the round has paused it.
	judge.mu.Lock()
	judge.paused, judge.usable, judge.waiting = false, 2, map[string]bool{"m1": true}
	judge.mu.Unlock()
	now = now.Add(10 * time.Minute)
	if _, err := cycle(context.Background(), &r); err != nil {
		t.Fatal(err)
	}
	judged := []string{}
	for _, c := range judge.cases {
		judged = append(judged, c.Listing.Title+"@"+c.Seller.Name)
	}
	if len(judge.cases) != 1 || judge.cases[0].Seller.Name == "m1" || inspector.photos != fingerprints+1 {
		t.Fatalf("judged %v, %d photo requests after the fingerprints", judged, inspector.photos-fingerprints)
	}
}

// A listing page that did not load is not saved as checked, so a later check
// tries it again; one that is gone (or failed too often) is saved, and not
// asked for again.
func TestFailedListingPagesAreTriedAgain(t *testing.T) {
	s, c, now := testStore(t), dealConfig(), time.Now()
	p := scamProduct("Werkt prima")
	p.Delivery, p.PriceCents = "Verzenden", ptr(int64(22000))
	inspector := &fakeInspector{seller: marktplaats.SellerCheck{CheckedMS: now.UnixMilli()}}
	r := Runner{Store: asScraper(t, s), Config: c, Searcher: &fakeSearcher{Products: []marktplaats.Product{p}}, Inspector: inspector, Now: func() time.Time { return now }}
	for i, step := range []struct {
		listingErr error
		saved      bool
	}{
		{errors.New("request through the scraper's proxy failed or timed out"), false},
		{fmt.Errorf("listing removed: %w", marktplaats.ErrListingUnreadable), true},
	} {
		inspector.listingErr = step.listingErr
		if _, err := cycle(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
		listing, _, _, err := s.Checks(context.Background(), p)
		if err != nil || (listing != nil) != step.saved {
			t.Fatalf("step %d: listing check %+v, %v", i, listing, err)
		}
		now = now.Add(10 * time.Minute)
	}
	if inspector.listings != 2 || inspector.sellers != 1 {
		t.Fatalf("%+v", inspector)
	}
}
