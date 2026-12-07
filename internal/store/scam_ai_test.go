package store

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"
	"time"

	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/scam"
)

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

func TestMatchPhotosAcrossSellers(t *testing.T) {
	s, now := testStore(t), time.Now()
	hash, _ := scam.HashPhoto(testPhoto(t, 3, 147, 196, 80))
	first := scamProduct("")
	first.ID, first.Title, first.Seller = "m1", "Mac mini M4", marktplaats.Seller{ID: 1, Name: "Old account"}
	if m, err := s.MatchPhotos(context.Background(), first, []uint64{hash}, now); err != nil || len(m) != 0 {
		t.Fatal(m, err)
	}
	relist := first
	relist.ID = "m2"
	if m, _ := s.MatchPhotos(context.Background(), relist, []uint64{hash ^ 1}, now); len(m) != 0 {
		t.Fatal("same seller's relisting flagged", m)
	}
	other := first
	other.ID, other.Seller = "m3", marktplaats.Seller{ID: 2, Name: "New account"}
	// The matches are described from the listings a search stored.
	if err := s.storeProducts(context.Background(), []marktplaats.Product{first, relist, other}, now); err != nil {
		t.Fatal(err)
	}
	m, err := s.MatchPhotos(context.Background(), other, []uint64{hash ^ 0b101}, now)
	if err != nil || len(m) != 2 || m[0].SellerName != "Old account" {
		t.Fatal(m, err)
	}
	if m, _ := s.MatchPhotos(context.Background(), other, []uint64{hash}, now.Add(scam.PhotoRetention+time.Hour)); len(m) != 0 {
		t.Fatal("expired photos still matched", m)
	}
}

func TestAIModelRoundTrip(t *testing.T) {
	s := testStore(t)
	// A new database has no choice.
	if got, err := s.AIModel(t.Context()); got != "" || err != nil {
		t.Fatalf("AIModel() = %q, %v; want none", got, err)
	}
	for _, model := range []string{"gpt-7-mini", "o5", ""} {
		if err := s.SetAIModel(t.Context(), model); err != nil {
			t.Fatal(err)
		}
		if got, err := s.AIModel(t.Context()); got != model || err != nil {
			t.Fatalf("AIModel() = %q, %v; want %q", got, err, model)
		}
	}
}
