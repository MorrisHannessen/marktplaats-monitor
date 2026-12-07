package products

import (
	"testing"
	"time"
)

func TestUpsertListingsRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name     string
		seenAt   time.Time
		listings []SeenListing
	}{
		{name: "listing without ID", seenAt: time.Now(), listings: []SeenListing{{Title: "no id"}}},
		{name: "zero seenAt", listings: []SeenListing{{ID: "m1", Title: "t"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := (&Store{}).UpsertListings(t.Context(), tt.seenAt, tt.listings); err == nil {
				t.Fatal("UpsertListings() error = nil, want an error")
			}
		})
	}
}

func TestSetListingDetailsRequiresCheckedAt(t *testing.T) {
	if err := (&Store{}).SetListingDetails(t.Context(), "m1", Details{}); err == nil {
		t.Fatal("SetListingDetails() error = nil, want an error without CheckedAt")
	}
}
