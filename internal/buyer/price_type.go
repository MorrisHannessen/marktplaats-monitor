package buyer

import "strings"

// BidPriceType reports a listing's price type that asks for bids: "MIN_BID",
// "BID", "FAST_BID" or "BID_FROM", in any case.
func BidPriceType(t string) bool {
	switch strings.ToUpper(t) {
	case "MIN_BID", "BID", "FAST_BID", "BID_FROM":
		return true
	}
	return false
}
