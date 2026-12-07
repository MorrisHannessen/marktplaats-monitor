package buyer

import (
	"strings"
	"time"
)

// The pickup (#81): when and where the user picks the product up, as the
// agent agreed with the seller. Its limits are in one place, so the user's
// choices can be changed later.
const (
	// PickupMinAhead and PickupMaxAhead bound when a pickup may be planned:
	// not sooner than two hours from now, not later than two weeks.
	PickupMinAhead = 2 * time.Hour
	PickupMaxAhead = 14 * 24 * time.Hour
	// PickupReminderBefore is when the user is reminded, once ("lukt het?").
	PickupReminderBefore = 2 * time.Hour
	// PickupCheckAfter is when "Gelukt?" is asked, and PickupCheckAgain when
	// it is asked once more without an answer; PickupChecks is how often.
	PickupCheckAfter = 2 * time.Hour
	PickupCheckAgain = 24 * time.Hour
	PickupChecks     = 2
	// PickupPlaceRetention is how long after the pickup time the seller's
	// address and name are kept: then they are blanked, whatever the state.
	PickupPlaceRetention = 7 * 24 * time.Hour
	// MaxPickupPlace and MaxPickupName are the longest place and seller name.
	MaxPickupPlace = 200
	MaxPickupName  = 60
)

// PickupMapURL is the map link the user gets for a pickup place.
const PickupMapURL = "https://www.google.com/maps/search/?api=1&query="

// Pickup is an agreed pickup: when, where, and the seller's name if known.
type Pickup struct {
	At         time.Time `json:"at"`
	Place      string    `json:"place"`
	SellerName string    `json:"seller_name,omitempty"`
	// DistanceAsked: the guard held it for its distance, so a yes to it is a
	// yes to the distance too.
	DistanceAsked bool `json:"distance_asked,omitempty"`
}

// Validate checks a pickup's shape; whether it fits the user's times is the
// guards' job.
func (p Pickup) Validate() error {
	switch {
	case p.At.IsZero():
		return invalid("a pickup has a time")
	case strings.TrimSpace(p.Place) == "" || !TextOK(p.Place, MaxPickupPlace):
		return invalid("a pickup has a place of at most %d characters", MaxPickupPlace)
	case !TextOK(p.SellerName, MaxPickupName):
		return invalid("the seller's name is at most %d characters", MaxPickupName)
	}
	return nil
}
