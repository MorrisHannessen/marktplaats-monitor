package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"marktplaats-monitor/internal/i18n"
)

// The Koopregels (#76): per product, what the AI buyer may do on its own;
// everything outside them is a question to the user. With nothing set, the
// rules are off and the AI does nothing. Only admins can see and set them for
// now (#83); removing an admin switches their rules off.
//
// The JSON is a contract: the rules are stored as JSON on the product
// (watches.buy_rules), and a negotiation keeps a copy of the rules it started
// with (#77). So:
//
//  1. Every change to the JSON bumps BuyRulesVersion: a new field, a renamed
//     or removed one, a new value of an enum, or a changed meaning. The same
//     goes for BuyerAccountVersion.
//  2. Reading is strict. ReadBuyRules fails when the version is missing or
//     newer than this build knows, when there is a field this build doesn't
//     know at a version it does know, when a field is null that can't be,
//     when rules that are on leave out any field, and when the rules fail
//     validation. The caller treats a failure as off: the AI does nothing on
//     its own. Only rules that are off may be partial: what they leave out is
//     the default, which allows nothing.
//  3. A snapshot is the full form: json.Marshal of the BuyRules that
//     ReadBuyRules returned, never the stored column, which for a product
//     never saved holds only {"version": 1, "mode": "off"}.
//  4. A field added later has a default that is the safe choice, so an old
//     snapshot read by a new build never allows more than it did. Changing a
//     default is a change to the JSON too (rule 1).
//  5. testdata/buy_rules_v1.json is a full v1 example that must read and
//     marshal back the same. Changing it means a new version.

// BuyRulesVersion is the version of the BuyRules JSON this build writes and reads.
const BuyRulesVersion = 1

// BuyerAccountVersion is the version of the BuyerAccount JSON.
const BuyerAccountVersion = 1

// The values of BuyRules.Mode.
const (
	BuyModeOff  = "off"  // the AI does nothing
	BuyModeAsk  = "ask"  // the AI asks the user before every step
	BuyModeAuto = "auto" // the AI acts on its own inside the limits
)

// BuyRules are the limits the AI buyer works inside, for one product.
type BuyRules struct {
	Version     int            `json:"version"`
	Mode        string         `json:"mode"`
	Price       BuyPrice       `json:"price"`
	BidListings BuyBidListings `json:"bid_listings"`
	Pickup      BuyPickup      `json:"pickup"`
	Shipping    BuyShipping    `json:"shipping"`
	// PayWithoutYes: may it pay without the user's yes. Needs shipping and a
	// spend cap on the account.
	PayWithoutYes bool            `json:"pay_without_yes"`
	Scam          BuyScam         `json:"scam"`
	Negotiations  BuyNegotiations `json:"negotiations"`
	// Tone is a short note on how to write, such as "kort en vriendelijk".
	Tone string `json:"tone"`
}

// BuyPrice is what the AI bids and pays.
type BuyPrice struct {
	// Opening is "percent" (OpeningPercent of the asking price) or a range of
	// the price checker: "lowball", "good_deal" or "fair"; the opening bid is
	// the low end of that range.
	Opening        string `json:"opening"`
	OpeningPercent int    `json:"opening_percent"`
	// MaxCents is the most it may pay; StepCents what it bids up in.
	MaxCents  *int64 `json:"max_cents"`
	StepCents int64  `json:"step_cents"`
}

// BuyBidListings: may it bid on listings that ask for bids, and the most it
// bids there; nil is Price.MaxCents.
type BuyBidListings struct {
	Allowed  bool   `json:"allowed"`
	MaxCents *int64 `json:"max_cents"`
}

// BuyPickup: may it plan a pickup, and how far, in km from the product's
// postcode.
type BuyPickup struct {
	Allowed bool `json:"allowed"`
	MaxKm   int  `json:"max_km"`
}

// BuyShipping: may it order with shipping, the most shipping may cost, and
// whether only with buyer protection.
type BuyShipping struct {
	Allowed                 bool  `json:"allowed"`
	MaxCostCents            int64 `json:"max_cost_cents"`
	OnlyWithBuyerProtection bool  `json:"only_with_buyer_protection"`
}

// BuyScam: from which scam verdict the AI never acts on its own: "possible",
// "likely", or "percent" (from StopPercent).
type BuyScam struct {
	StopFrom    string `json:"stop_from"`
	StopPercent *int   `json:"stop_percent"`
}

// BuyNegotiations: how many may be open at once for the product, and whether
// the others stop when one is agreed.
type BuyNegotiations struct {
	MaxOpen          int  `json:"max_open"`
	StopOthersOnDeal bool `json:"stop_others_on_deal"`
}

// DefaultBuyRules are the rules of a product nobody set: off.
func DefaultBuyRules() BuyRules {
	var r BuyRules
	r.Version, r.Mode = BuyRulesVersion, BuyModeOff
	r.Price.Opening, r.Price.OpeningPercent, r.Price.StepCents = "good_deal", 80, 500
	r.Pickup.MaxKm = 25
	r.Shipping.MaxCostCents, r.Shipping.OnlyWithBuyerProtection = 1000, true
	r.Scam.StopFrom = "possible"
	r.Negotiations.MaxOpen, r.Negotiations.StopOthersOnDeal = 1, true
	return r
}

// On says whether the AI may do anything for the product.
func (r BuyRules) On() bool { return r.Mode == BuyModeAsk || r.Mode == BuyModeAuto }

// PickupTime is a time slot in which a pickup is possible.
type PickupTime struct {
	Day  string `json:"day"`  // mon, tue, wed, thu, fri, sat or sun
	From string `json:"from"` // HH:MM
	To   string `json:"to"`   // HH:MM, after From
}

// BuyerAccount are the Koopregels of an account, the same for all its
// products.
type BuyerAccount struct {
	Version int `json:"version"`
	// FirstName is the name the AI signs with.
	FirstName string `json:"first_name"`
	// PickupTimes are when a pickup is possible.
	PickupTimes []PickupTime `json:"pickup_times"`
	// The most the AI may pay without a yes, per day and per week.
	SpendCapDayCents  *int64 `json:"spend_cap_day_cents"`
	SpendCapWeekCents *int64 `json:"spend_cap_week_cents"`
	// The user's own phone number, street and house number, and postcode
	// (#151), each optional. They never go to the AI: the guard holds a
	// message that names one of them until the user says yes. Stored apart
	// from the settings (OwnDetails), so a rollback ignores them.
	Phone    string `json:"phone,omitempty"`
	Street   string `json:"street,omitempty"`
	Postcode string `json:"postcode,omitempty"`
}

// OwnDetails are BuyerAccount's own details as stored, in buyer_accounts.own.
type OwnDetails struct {
	Phone    string `json:"phone,omitempty"`
	Street   string `json:"street,omitempty"`
	Postcode string `json:"postcode,omitempty"`
}

// Split is a without its own details, to store as the settings, and the
// details.
func (a BuyerAccount) Split() (BuyerAccount, OwnDetails) {
	o := OwnDetails{Phone: a.Phone, Street: a.Street, Postcode: a.Postcode}
	a.Phone, a.Street, a.Postcode = "", "", ""
	return a, o
}

// WithOwn is a with stored details o; details this build can't read are
// left out.
func (a BuyerAccount) WithOwn(o OwnDetails) (BuyerAccount, error) {
	b := a
	b.Phone, b.Street, b.Postcode = o.Phone, o.Street, o.Postcode
	if err := b.Validate(); err != nil {
		return a, err
	}
	return b, nil
}

// Own are the account's own details as the guard looks for them: the phone
// number's last nine digits (06…, +316… and 00316… alike), the street and
// house number, and the postcode.
func (a BuyerAccount) Own() []string {
	var out []string
	if digits := digitsOf(a.Phone); len(digits) >= 9 {
		out = append(out, digits[len(digits)-9:])
	}
	for _, s := range []string{a.Street, a.Postcode} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// DefaultBuyerAccount are the account's rules before it saved any.
func DefaultBuyerAccount() BuyerAccount {
	return BuyerAccount{Version: BuyerAccountVersion, PickupTimes: []PickupTime{}}
}

// HasSpendCap says whether a spend cap per day or per week is set.
func (a BuyerAccount) HasSpendCap() bool {
	return a.SpendCapDayCents != nil || a.SpendCapWeekCents != nil
}

// Why stored rules can't be read (ReadBuyRules, ReadBuyerAccount). The caller
// treats them as off.
var (
	ErrBuyRulesNoVersion = errors.New("buy rules have no version")
	ErrBuyRulesNewer     = errors.New("buy rules are newer than this build")
	ErrBuyRulesInvalid   = errors.New("buy rules are not valid")
)

// The limits of the rules.
const (
	maxBuyJSON        = 16384
	maxBuyCents       = 10_000_000 // €100,000
	maxShippingCents  = 100_000    // €1000
	maxToneLen        = 200
	maxFirstNameLen   = 40
	maxStreetLen      = 80
	maxPickupTimes    = 21
	minStepCents      = 100
	maxStepCents      = 100_000
	maxPickupKm       = 300
	maxOpenNegotiated = 10
)

var (
	buyOpenings  = []string{"percent", "lowball", "good_deal", "fair"}
	buyScamStops = []string{"possible", "likely", "percent"}
	buyDays      = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}
	clockPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	// A Dutch phone number: 0 and nine digits, or +31 or 0031 and nine,
	// with spaces, dashes or brackets. The guard looks for its last nine.
	phonePattern    = regexp.MustCompile(`^\+?[0-9][0-9 ()-]{7,22}$`)
	phoneDigits     = regexp.MustCompile(`^(?:0|31|0031)[1-9][0-9]{8}$`)
	postcodePattern = regexp.MustCompile(`^[1-9][0-9]{3} [A-Z]{2}$`)
	// A street and house number: a letter and a digit at least.
	streetPattern = regexp.MustCompile(`\pL.*[0-9]|[0-9].*\pL`)
)

// Postcode writes a Dutch postcode as "1234 AB".
func Postcode(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if len(s) == 6 {
		return s[:4] + " " + s[4:]
	}
	return s
}

// decodeStrict reads b into v (which holds the defaults): fields b leaves out
// keep them, and an unknown field, a field named in other letter case or
// named twice, null for a field that can't be null, or anything after the
// object is an error.
func decodeStrict(b []byte, v any) error {
	if len(b) > maxBuyJSON {
		return errors.New("too large")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("data after the object")
	}
	return exactKeys(json.NewDecoder(bytes.NewReader(b)), reflect.TypeOf(v).Elem(), false)
}

// exactKeys walks the next value of d as a value of type t, and fails on a
// key that isn't exactly the JSON name of a field of t, or that comes twice:
// encoding/json takes "MODE" for "mode", and the last of two of the same,
// while the queries that read the stored JSON don't. It also fails on null
// for anything but a pointer or a list (encoding/json would keep the default
// there), and with full on an object that leaves out a field.
func exactKeys(d *json.Decoder, t reflect.Type, full bool) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil && t.Kind() != reflect.Pointer && t.Kind() != reflect.Slice {
		return errors.New("null for a field that can't be null")
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch token {
	case json.Delim('{'):
		fields := map[string]reflect.Type{}
		if t.Kind() == reflect.Struct {
			for i := range t.NumField() {
				name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
				fields[name] = t.Field(i).Type
			}
		}
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, _ := key.(string)
			field, ok := fields[name]
			if !ok || seen[name] {
				return errors.New("unknown or repeated field")
			}
			seen[name] = true
			if err := exactKeys(d, field, full); err != nil {
				return err
			}
		}
		if full && len(seen) != len(fields) {
			return errors.New("a field is missing")
		}
	case json.Delim('['):
		if t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		for d.More() {
			if err := exactKeys(d, t, full); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = d.Token() // the closing } or ]
	return err
}

// DecodeBuyRules reads rules sent by the page: what they leave out is the
// default, text is trimmed, and the version is absent or this build's.
func DecodeBuyRules(b []byte) (BuyRules, error) {
	r := DefaultBuyRules()
	if decodeStrict(b, &r) != nil || isNull(b) {
		return DefaultBuyRules(), i18n.E("buy.invalid")
	}
	if r.Version != BuyRulesVersion {
		return DefaultBuyRules(), i18n.E("buy.version")
	}
	r.Tone = strings.Trim(r.Tone, " ")
	if r.Scam.StopFrom != "percent" {
		r.Scam.StopPercent = nil
	}
	return r, r.Validate()
}

// ReadBuyRules reads stored rules or a negotiation's snapshot, by the rules
// at the top of this file. On an error the rules are off (the defaults).
func ReadBuyRules(b []byte) (BuyRules, error) {
	if err := checkVersion(b, BuyRulesVersion); err != nil {
		return DefaultBuyRules(), err
	}
	r := DefaultBuyRules()
	if decodeStrict(b, &r) != nil || r.Validate() != nil {
		return DefaultBuyRules(), ErrBuyRulesInvalid
	}
	// Rules that are on name every field: none takes this build's default.
	if r.Mode != BuyModeOff && exactKeys(json.NewDecoder(bytes.NewReader(b)), reflect.TypeFor[BuyRules](), true) != nil {
		return DefaultBuyRules(), ErrBuyRulesInvalid
	}
	return r, nil
}

// DecodeBuyerAccount reads an account's rules sent by the page, like
// DecodeBuyRules.
func DecodeBuyerAccount(b []byte) (BuyerAccount, error) {
	a := DefaultBuyerAccount()
	if decodeStrict(b, &a) != nil || isNull(b) {
		return DefaultBuyerAccount(), i18n.E("buy.invalid")
	}
	if a.Version != BuyerAccountVersion {
		return DefaultBuyerAccount(), i18n.E("buy.version")
	}
	a.FirstName = strings.Trim(a.FirstName, " ")
	a.Phone, a.Street = strings.TrimSpace(a.Phone), strings.Join(strings.Fields(a.Street), " ")
	if a.Postcode = strings.TrimSpace(a.Postcode); a.Postcode != "" {
		a.Postcode = Postcode(a.Postcode)
	}
	if a.PickupTimes == nil {
		a.PickupTimes = []PickupTime{}
	}
	return a, a.Validate()
}

// ReadBuyerAccount reads an account's stored rules, like ReadBuyRules. On an
// error they are the defaults, which have no spend cap.
func ReadBuyerAccount(b []byte) (BuyerAccount, error) {
	if err := checkVersion(b, BuyerAccountVersion); err != nil {
		return DefaultBuyerAccount(), err
	}
	a := DefaultBuyerAccount()
	if decodeStrict(b, &a) != nil || a.Validate() != nil {
		return DefaultBuyerAccount(), ErrBuyRulesInvalid
	}
	if a.PickupTimes == nil {
		a.PickupTimes = []PickupTime{}
	}
	return a, nil
}

// checkVersion fails unless b is an object with a version this build knows.
func checkVersion(b []byte, current int) error {
	var head struct {
		Version *int `json:"version"`
	}
	if len(b) > maxBuyJSON || json.Unmarshal(b, &head) != nil || isNull(b) {
		return ErrBuyRulesInvalid
	}
	switch {
	case head.Version == nil:
		return ErrBuyRulesNoVersion
	case *head.Version > current:
		return ErrBuyRulesNewer
	case *head.Version < 1:
		return ErrBuyRulesInvalid
	}
	return nil
}

func isNull(b []byte) bool { return bytes.Equal(bytes.TrimSpace(b), []byte("null")) }

// cleanText says whether s is valid UTF-8 without spaces around it and
// without control or format characters: no NUL, line breaks, tabs, line or
// paragraph separators, or marks that turn the writing direction. The
// zero-width joiner and non-joiner may stay: emoji and some names need them.
func cleanText(s string) bool {
	return utf8.ValidString(s) && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r != '\u200c' && r != '\u200d' && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

// digitsOf is the digits of s.
func digitsOf(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// alnumCount is how many letters and digits s has.
func alnumCount(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// amountOK says whether an amount that may be left out is between 1 cent and max.
func amountOK(cents *int64, max int64) bool { return cents == nil || *cents > 0 && *cents <= max }

// Validate keeps the rules in ranges that mean something. Every field is
// checked in every mode, so saved rules can always be switched on.
func (r BuyRules) Validate() error {
	p := r.Price
	switch {
	case r.Version != BuyRulesVersion:
		return i18n.E("buy.version")
	case !slices.Contains([]string{BuyModeOff, BuyModeAsk, BuyModeAuto}, r.Mode):
		return i18n.E("buy.mode")
	case !slices.Contains(buyOpenings, p.Opening):
		return i18n.E("buy.opening")
	case p.OpeningPercent < 30 || p.OpeningPercent > 100:
		return i18n.E("buy.opening_percent")
	case !amountOK(p.MaxCents, maxBuyCents):
		return i18n.E("buy.max_price")
	case p.StepCents < minStepCents || p.StepCents > maxStepCents:
		return i18n.E("buy.step")
	case !amountOK(r.BidListings.MaxCents, maxBuyCents),
		r.BidListings.MaxCents != nil && p.MaxCents != nil && *r.BidListings.MaxCents > *p.MaxCents:
		return i18n.E("buy.bid_max")
	case r.Pickup.MaxKm < 1 || r.Pickup.MaxKm > maxPickupKm:
		return i18n.E("buy.pickup_km")
	case r.Shipping.MaxCostCents < 0 || r.Shipping.MaxCostCents > maxShippingCents:
		return i18n.E("buy.shipping_cost")
	case r.PayWithoutYes && !r.Shipping.Allowed:
		return i18n.E("buy.pay_needs_shipping")
	case !slices.Contains(buyScamStops, r.Scam.StopFrom),
		(r.Scam.StopFrom == "percent") != (r.Scam.StopPercent != nil),
		r.Scam.StopPercent != nil && (*r.Scam.StopPercent < 1 || *r.Scam.StopPercent > 100):
		return i18n.E("buy.scam")
	case r.Negotiations.MaxOpen < 1 || r.Negotiations.MaxOpen > maxOpenNegotiated:
		return i18n.E("buy.max_open")
	case !cleanText(r.Tone):
		return i18n.E("buy.text")
	case utf8.RuneCountInString(r.Tone) > maxToneLen:
		return i18n.E("buy.tone", maxToneLen)
	case r.Mode == BuyModeAuto && p.MaxCents == nil:
		return i18n.E("buy.auto_needs_max")
	case r.Mode == BuyModeAuto && !r.Pickup.Allowed && !r.Shipping.Allowed:
		return i18n.E("buy.auto_needs_delivery")
	}
	return nil
}

// Validate keeps an account's rules in ranges that mean something.
func (a BuyerAccount) Validate() error {
	switch {
	case a.Version != BuyerAccountVersion:
		return i18n.E("buy.version")
	case !cleanText(a.FirstName):
		return i18n.E("buy.text")
	case utf8.RuneCountInString(a.FirstName) > maxFirstNameLen:
		return i18n.E("buy.first_name", maxFirstNameLen)
	case len(a.PickupTimes) > maxPickupTimes:
		return i18n.E("buy.pickup_times", maxPickupTimes)
	case !amountOK(a.SpendCapDayCents, maxBuyCents), !amountOK(a.SpendCapWeekCents, maxBuyCents),
		a.SpendCapDayCents != nil && a.SpendCapWeekCents != nil && *a.SpendCapWeekCents < *a.SpendCapDayCents:
		return i18n.E("buy.spend_cap")
	case a.Phone != "" && (!phonePattern.MatchString(a.Phone) || !phoneDigits.MatchString(digitsOf(a.Phone)) || strings.HasPrefix(a.Phone, "+") != strings.HasPrefix(digitsOf(a.Phone), "31")):
		return i18n.E("buy.phone")
	case a.Street != "" && (!cleanText(a.Street) || utf8.RuneCountInString(a.Street) > maxStreetLen || !streetPattern.MatchString(a.Street) || alnumCount(a.Street) < 3):
		return i18n.E("buy.street", maxStreetLen)
	case a.Postcode != "" && !postcodePattern.MatchString(a.Postcode):
		return i18n.E("buy.postcode")
	}
	for _, t := range a.PickupTimes {
		if !slices.Contains(buyDays, t.Day) || !clockPattern.MatchString(t.From) || !clockPattern.MatchString(t.To) || t.From >= t.To {
			return i18n.E("buy.pickup_time")
		}
	}
	return nil
}
