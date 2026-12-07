package marktplaats

import "time"

// SellerCheck is the public seller profile: verifications and review count.
type SellerCheck struct {
	BankVerified  bool    `json:"bank_verified"`
	PhoneVerified bool    `json:"phone_verified"`
	IDVerified    bool    `json:"id_verified"`
	Reviews       int     `json:"reviews"`
	Rating        float64 `json:"rating"`
	CheckedMS     int64   `json:"checked_ms"`
}

// ListingCheck holds details only available on the listing page.
type ListingCheck struct {
	ActiveYears *int   `json:"active_years"`
	Business    bool   `json:"business"`
	Description string `json:"description"`
	Images      int    `json:"images"`
	CheckedMS   int64  `json:"checked_ms"`

	ImageURLs       []string     `json:"image_urls,omitempty"`
	PostedMS        int64        `json:"posted_ms,omitempty"`
	Views           int          `json:"views,omitempty"`
	Favorites       int          `json:"favorites,omitempty"`
	BuyerProtection *bool        `json:"buyer_protection,omitempty"`
	BuyItNow        bool         `json:"buy_it_now,omitempty"`
	CountryLevel    bool         `json:"country_level,omitempty"`
	PhotosChecked   int          `json:"photos_checked,omitempty"`
	PhotoMatches    []PhotoMatch `json:"photo_matches,omitempty"`

	// Bids are the bids the page shows, for the price checker; the scam
	// checks don't keep them.
	Bids []Bid `json:"-"`
}

// Bid is one bid on a listing: the amount and when. The page also shows who
// bid; that is not read.
type Bid struct {
	Cents int64
	At    time.Time
}
