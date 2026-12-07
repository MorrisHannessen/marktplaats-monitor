package products

import (
	"testing"
	"time"
)

func TestUpsertSellersRequiresSeenAt(t *testing.T) {
	if err := (&Store{}).UpsertSellers(t.Context(), time.Time{}, []SeenSeller{{ID: 7, Name: "Jan"}}); err == nil {
		t.Fatal("UpsertSellers() error = nil, want an error for a zero seenAt")
	}
}

func TestUpsertSellersSkipsSellersWithoutID(t *testing.T) {
	// A Store without a database panics on any write, so success means nothing was written.
	if err := (&Store{}).UpsertSellers(t.Context(), time.Now(), []SeenSeller{{ID: 0, Name: "no seller"}, {ID: -1}}); err != nil {
		t.Fatalf("UpsertSellers() error = %v, want sellers without an ID skipped", err)
	}
}

func TestSetSellerProfileRequiresCheckedAt(t *testing.T) {
	if err := (&Store{}).SetSellerProfile(t.Context(), 7, Profile{}); err == nil {
		t.Fatal("SetSellerProfile() error = nil, want an error without CheckedAt")
	}
}
