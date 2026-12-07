package guard

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/config"
)

// A message after the deal (#146) can agree a pickup without
// confirm_pickup's checks ("Maandag 18:00 is goed"). It may propose times, so
// it isn't refused for naming one; but each time it names must be in the
// account's pickup times on its own day, or be the planned pickup's, and a
// time on a known date must be 2 hours to 14 days ahead, as with
// confirm_pickup. Otherwise the user is asked first.
//
// It errs on the side of asking: a time that reads two ways ("om 7") must
// fit both, unless "ochtend" or "avond" says which; a time the message turns
// down ("maandag kan ik niet") doesn't count; and a reply to a seller who
// named a day or time outside the pickup times must offer one inside them,
// or turn it down, or the user is asked: "Prima, tot dan!" would agree to it.
//
// A time belongs to the day named last before it, else the first one after
// it, else the seller's newest day, else the planned pickup's.

var (
	dayWord = regexp.MustCompile(`\b(?:(maandag|dinsdag|woensdag|donderdag|vrijdag|zaterdag|zondag)(?:ochtend|morgen|middag|avond)?\b|(overmorgen|morgen|vandaag|vanavond|vanmiddag|vanochtend|morgenochtend|morgenmiddag|morgenavond|weekend)\b|(ma|di|wo|do|vr|za|zat)\.?\s+(?:\d|om\b|rond\b|vanaf\b|tussen\b|van\b)|(zo)(?:\.\s*|\s+\d))`)
	// "6 maart", "6/3": a date.
	dateMonth = regexp.MustCompile(`\b(\d{1,2})\s+(januari|jan|februari|feb|maart|mrt|april|apr|mei|juni|jun|juli|jul|augustus|aug|september|sept|sep|oktober|okt|november|nov|december|dec)\b`)
	dateSlash = regexp.MustCompile(`\b(\d{1,2})/(\d{1,2})\b`)

	clockTime  = regexp.MustCompile(`(\d{1,2})(?:[:.]|u)(\d\d)\b`)
	omHour     = regexp.MustCompile(`\b(?:om|rond|vanaf|van|tot|tussen|en)\s+(\d{1,2})\b`)
	uurHour    = regexp.MustCompile(`(\d{1,2})\s?(?:uur|u)\b`)
	halfHour   = regexp.MustCompile(`\b(?:(vijf|tien|kwart)\s+(over|voor)\s+)?half\s+(\d{1,2})\b`)
	minuteHour = regexp.MustCompile(`\b(vijf|tien|kwart)\s+(over|voor)\s+(\d{1,2})\b`)
	// "over een uur", "binnen 20 minuten": an arrival from now.
	arrival = regexp.MustCompile(`\b(?:over|binnen)\s+(?:(een|1|2|3|4|5|6|\d{2})\s+(uur|uurtje|minuten|min)|(een|1|2|3)?\s*(kwartier|half uur))\b`)

	// "het is 1 uur rijden", "tot 3 dagen": a span, not a time of day.
	spanBefore = regexp.MustCompile(`\b(?:nog|ongeveer|zo'n|ruim|bijna|is|duurt|kost|al|maximaal|hooguit|minstens|hoogstens)\s*$`)
	spanAfter  = regexp.MustCompile(`^\s*(?:uur|u)?\s*(?:rijden|reizen|onderweg|later|eerder|geleden|extra|wachten|werk|weg)\b|^\s*(?:dagen|dag|weken|week|minuten|min|maanden|jaar|stuks|km|kilometer)\b`)
	// "€ 12,50", "17.50 euro", "tot 10 euro": an amount, not a time.
	moneyBefore = regexp.MustCompile(`(?:€|\beur|\beuro)\s*$`)
	moneyAfter  = regexp.MustCompile(`^\s*(?:€|euro\b|eur\b|,-|,\d)`)

	morningWord = regexp.MustCompile(`ochtend|'s morgens|\bmorgens\b|\bsochtends\b|'s ochtends`)
	eveningWord = regexp.MustCompile(`middag|avond|'s avonds|'s middags`)
	// A clause that turns a day or time down: "kan ik niet", "lukt helaas niet".
	turnsDown    = regexp.MustCompile(`\b(?:niet|geen|helaas)\b`)
	declines     = regexp.MustCompile(`\bhelaas\b|\b(?:lukt|kan|past|red)\b[^.!?]*\bniet\b`)
	clauseEnd    = regexp.MustCompile(`[.!?;,]|\b(?:maar|wel|of|en)\b`)
	aboutMeeting = regexp.MustCompile(`\b(?:ja|kan|kun|kunnen|past|lukt|goed|prima|ophalen|halen|haal|kom|langs|afspreken|schikt|ben ik|akkoord|afgesproken|deal|top|tot dan|oké|ok|okay|zeker|graag)\b`)
	aboutPickup  = regexp.MustCompile(`\b(?:ophalen|halen|haal|langskomen|kom ik|afhalen)\b`)
)

var dayIndex = map[string]time.Weekday{"zondag": 0, "maandag": 1, "dinsdag": 2, "woensdag": 3, "donderdag": 4, "vrijdag": 5, "zaterdag": 6,
	"zo": 0, "ma": 1, "di": 2, "wo": 3, "do": 4, "vr": 5, "za": 6, "zat": 6}

var months = map[string]time.Month{"januari": 1, "jan": 1, "februari": 2, "feb": 2, "maart": 3, "mrt": 3, "april": 4, "apr": 4, "mei": 5,
	"juni": 6, "jun": 6, "juli": 7, "jul": 7, "augustus": 8, "aug": 8, "september": 9, "sept": 9, "sep": 9, "oktober": 10, "okt": 10,
	"november": 11, "nov": 11, "december": 12, "dec": 12}

var numberWords = map[string]int{"een": 1, "vijf": 5, "tien": 10, "kwart": 15}

// namedDay is a day the text names: its weekdays (two for "weekend"), and
// its date when the text says which (vandaag, morgen, 6 maart), at midnight
// in Amsterdam.
type namedDay struct {
	at, end int
	days    []time.Weekday
	date    *time.Time
	// relative: vandaag or morgen, which mean another day once today ends.
	relative bool
}

// namedTime is a time of day the text names, as its possible "15:04"
// readings ("om 7" is 07:00 or 19:00), or an arrival from now ("over een
// uur").
type namedTime struct {
	at, end  int
	readings []string
	arrival  *time.Time
}

// pickupText is what checkPickupText found.
type pickupText struct {
	refusals []Refusal
	// deadline is when a held message stops making sense: 2 hours before
	// the first dated time it names, or the end of today for "vandaag" and
	// "morgen".
	deadline *time.Time
	// offers: the text names a day or time inside the limits; declines: it
	// turns one down.
	offers, declines bool
}

// pickupTextRefusals checks the days and times our text names after the deal
// (#146); planned is the pickup the text may name again.
func pickupTextRefusals(in Input, text string, planned *time.Time) []Refusal {
	return checkPickupText(in, text, planned, true, false).refusals
}

// acceptTimeRefusals checks an accept's text (#146): before the deal only a
// time of day it names counts, as agreeing one; "zaterdag ophalen?" is a
// question for after it.
func acceptTimeRefusals(in Input, text string) []Refusal {
	return checkPickupText(in, text, in.PlannedPickup, true, true).refusals
}

// pickupDeadline is when a question holding text should expire, nil for
// none sooner than usual.
func pickupDeadline(in Input, text string, planned *time.Time) *time.Time {
	return checkPickupText(in, text, planned, true, false).deadline
}

func checkPickupText(in Input, text string, planned *time.Time, ours, timesOnly bool) pickupText {
	var out pickupText
	t := strings.ToLower(text)
	now := in.Now.In(amsterdam)
	if planned != nil {
		p := planned.In(amsterdam)
		planned = &p
	}
	slots := in.PickupTimes
	if !in.Rules.Pickup.Allowed {
		// No pickup for this product: no time is inside the limits.
		slots = nil
	}
	// One refusal of each kind is enough.
	refuse := func(r Refusal) {
		if !slices.ContainsFunc(out.refusals, func(x Refusal) bool { return x.Kind == r.Kind }) {
			out.refusals = append(out.refusals, r)
		}
	}
	soonest := func(at time.Time) {
		if out.deadline == nil || at.Before(*out.deadline) {
			out.deadline = &at
		}
	}
	days, times := namedDays(t, now), namedTimes(t, now)
	// The seller's newest days stand in for a day our text doesn't name.
	var sellerDays []namedDay
	sellerOutside := false
	if ours && in.SellerText != "" && afterDeal(in) {
		sellerDays = namedDays(strings.ToLower(in.SellerText), now)
		sellerOutside = len(checkPickupText(in, in.SellerText, planned, false, false).refusals) > 0
	}
	out.declines = declines.MatchString(t)
	part := ""
	switch m, e := morningWord.MatchString(t), eveningWord.MatchString(t); {
	case m && !e:
		part = "am"
	case e && !m:
		part = "pm"
	}
	isPlanned := func(d *namedDay, hm string) bool {
		if planned == nil {
			return false
		}
		if d != nil && (d.date != nil && !sameDay(*d.date, *planned) || d.date == nil && !slices.Contains(d.days, planned.Weekday())) {
			return false
		}
		return hm == "" || hm == planned.Format("15:04")
	}
	paired := map[int]bool{}
	for _, tm := range times {
		if declined(t, tm.at, tm.end) {
			continue
		}
		if tm.arrival != nil {
			out.offers = true
			soonest(now.Add(-time.Minute))
			a := tm.arrival.In(amsterdam)
			if !inSlots(a.Format("15:04"), []time.Weekday{a.Weekday()}, slots) {
				refuse(Refusal{buyer.AboutSomeElse, "het bericht noemt een aankomsttijd buiten je ophaaltijden"})
			}
			if a.Before(now.Add(buyer.PickupMinAhead)) {
				refuse(Refusal{buyer.AboutUnclear, "het bericht noemt een ophaaltijd die niet tussen 2 uur en 14 dagen vanaf nu ligt"})
			}
			continue
		}
		d := dayOf(days, tm.at, t)
		if d != nil {
			paired[d.at] = true
		} else if len(sellerDays) > 0 {
			d = &sellerDays[len(sellerDays)-1]
		}
		readings := tm.readings
		if len(readings) > 1 {
			// Nobody picks up at 23:00 or 04:00: "om 11" is 11:00.
			var likely []string
			for _, r := range readings {
				if r >= "07:00" && r < "22:00" {
					likely = append(likely, r)
				}
			}
			if len(likely) > 0 {
				readings = likely
			}
		}
		if len(readings) > 1 && part != "" {
			if part == "pm" {
				readings = readings[1:]
			} else {
				readings = readings[:1]
			}
		}
		if d != nil && d.date != nil {
			for _, r := range readings {
				at := onDate(*d.date, r)
				if !isPlanned(d, r) && (at.Before(in.Now.Add(buyer.PickupMinAhead)) || at.After(in.Now.Add(buyer.PickupMaxAhead))) {
					refuse(Refusal{buyer.AboutUnclear, fmt.Sprintf("het bericht noemt een ophaaltijd die niet tussen 2 uur en 14 dagen vanaf nu ligt (%s)", r)})
				}
				soonest(at.Add(-buyer.PickupMinAhead))
			}
		}
		if slices.ContainsFunc(readings, func(r string) bool { return isPlanned(d, r) }) {
			out.offers = true
			continue
		}
		on := []time.Weekday(nil)
		switch {
		case d != nil:
			on = d.days
		case planned != nil:
			on = []time.Weekday{planned.Weekday()}
		}
		// Every reading must fit: "om 7" may mean 07:00 to the seller.
		for _, r := range readings {
			if !inSlots(r, on, slots) {
				refuse(Refusal{buyer.AboutSomeElse, fmt.Sprintf("het bericht noemt een tijd buiten je ophaaltijden (%s)", strings.Join(readings, " of "))})
				break
			}
		}
		out.offers = true
	}
	meeting := aboutMeeting.MatchString(t) || strings.Contains(t, "?")
	if !in.Rules.Pickup.Allowed {
		meeting = aboutPickup.MatchString(t)
	}
	if timesOnly {
		meeting = false
	}
	for i := range days {
		d := &days[i]
		if d.relative {
			soonest(endOfDay(now))
		}
		if paired[d.at] || declined(t, d.at, d.end) || !meeting {
			continue
		}
		out.offers = true
		if isPlanned(d, "") {
			continue
		}
		if !slices.ContainsFunc(slots, func(p config.PickupTime) bool { return slices.Contains(d.days, weekdayOf(p.Day)) }) {
			refuse(Refusal{buyer.AboutSomeElse, fmt.Sprintf("het bericht noemt een dag buiten je ophaaltijden (%s)", t[d.at:d.end])})
		}
		if d.date != nil && (d.date.Before(dayStart(in.Now)) || d.date.After(in.Now.Add(buyer.PickupMaxAhead))) {
			refuse(Refusal{buyer.AboutUnclear, "het bericht noemt een ophaaldag die niet binnen 14 dagen ligt"})
		}
	}
	if len(out.refusals) > 0 {
		out.offers = false
	}
	// The seller named a day or time outside the limits: our reply offers one
	// inside them or turns it down, or the user is asked.
	if sellerOutside && !out.offers && !out.declines && aboutMeeting.MatchString(t) {
		refuse(Refusal{buyer.AboutSomeElse, "de verkoper noemt een dag of tijd buiten je ophaaltijden, en dit antwoord zegt geen andere"})
	}
	return out
}

// declined reports whether the clause around a day or time turns it down:
// "maandag kan ik niet", "18:00 lukt helaas niet".
func declined(t string, start, end int) bool {
	rest := t[end:]
	if loc := clauseEnd.FindStringIndex(rest); loc != nil {
		rest = rest[:loc[0]]
	}
	before := t[:start]
	if i := strings.LastIndexAny(before, ".!?;,"); i >= 0 {
		before = before[i+1:]
	}
	return turnsDown.MatchString(rest) || strings.Contains(before, "helaas")
}

// dayOf is the day a time at position at belongs to: in its own sentence
// the one named last before it, else the first one after it; else the one
// named last before its sentence; else none.
func dayOf(days []namedDay, at int, t string) *namedDay {
	from := strings.LastIndexAny(t[:at], ".!?;") + 1
	to := len(t)
	if i := strings.IndexAny(t[at:], ".!?;"); i >= 0 {
		to = at + i
	}
	var before, after, earlier *namedDay
	for i := range days {
		d := &days[i]
		switch {
		case d.at >= from && d.at < at:
			before = d
		case d.at > at && d.at < to && after == nil:
			after = d
		case d.at < from:
			earlier = d
		}
	}
	switch {
	case before != nil:
		return before
	case after != nil:
		return after
	}
	return earlier
}

func weekdayOf(day string) time.Weekday {
	return time.Weekday(slices.Index(weekdays[:], day))
}

// inSlots reports whether hh:mm is within a pickup time on one of days (any
// day, without them). The end doesn't count, as in InPickupTimes.
func inSlots(hm string, days []time.Weekday, slots []config.PickupTime) bool {
	for _, p := range slots {
		if (len(days) == 0 || slices.Contains(days, weekdayOf(p.Day))) && hm >= p.From && hm < p.To {
			return true
		}
	}
	return false
}

func onDate(date time.Time, hm string) time.Time {
	h, _ := strconv.Atoi(hm[:2])
	m, _ := strconv.Atoi(hm[3:])
	return time.Date(date.Year(), date.Month(), date.Day(), h, m, 0, 0, amsterdam)
}

func dayStart(t time.Time) time.Time {
	t = t.In(amsterdam)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, amsterdam)
}

func endOfDay(t time.Time) time.Time { return dayStart(t).AddDate(0, 0, 1) }

func sameDay(a, b time.Time) bool {
	a, b = a.In(amsterdam), b.In(amsterdam)
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

// namedDays are the days t names, in order.
func namedDays(t string, now time.Time) []namedDay {
	today := dayStart(now)
	var out []namedDay
	dated := func(at, end int, date time.Time, relative bool) {
		out = append(out, namedDay{at: at, end: end, days: []time.Weekday{date.Weekday()}, date: &date, relative: relative})
	}
	for _, loc := range dayWord.FindAllStringSubmatchIndex(t, -1) {
		var w string
		for g := 2; g < len(loc); g += 2 {
			if loc[g] >= 0 {
				w = t[loc[g]:loc[g+1]]
				break
			}
		}
		switch {
		case w == "overmorgen":
			dated(loc[0], loc[1], today.AddDate(0, 0, 2), true)
		case strings.HasPrefix(w, "morgen"):
			dated(loc[0], loc[1], today.AddDate(0, 0, 1), true)
		case w == "vandaag" || strings.HasPrefix(w, "van"):
			dated(loc[0], loc[1], today, true)
		case w == "weekend":
			out = append(out, namedDay{at: loc[0], end: loc[1], days: []time.Weekday{time.Saturday, time.Sunday}})
		default:
			out = append(out, namedDay{at: loc[0], end: loc[1], days: []time.Weekday{dayIndex[w]}})
		}
	}
	date := func(at, end, day int, month time.Month) {
		if day < 1 || day > 31 || month < 1 || month > 12 {
			return
		}
		d := time.Date(today.Year(), month, day, 0, 0, 0, 0, amsterdam)
		if d.Day() != day {
			return
		}
		if d.Before(today) {
			d = d.AddDate(1, 0, 0)
		}
		dated(at, end, d, false)
	}
	for _, loc := range dateMonth.FindAllStringSubmatchIndex(t, -1) {
		day, _ := strconv.Atoi(t[loc[2]:loc[3]])
		date(loc[0], loc[1], day, months[t[loc[4]:loc[5]]])
	}
	for _, loc := range dateSlash.FindAllStringSubmatchIndex(t, -1) {
		day, _ := strconv.Atoi(t[loc[2]:loc[3]])
		month, _ := strconv.Atoi(t[loc[4]:loc[5]])
		date(loc[0], loc[1], day, time.Month(month))
	}
	slices.SortFunc(out, func(a, b namedDay) int { return a.at - b.at })
	return out
}

// namedTimes are the times of day t names, in order.
func namedTimes(t string, now time.Time) []namedTime {
	var out []namedTime
	add := func(at, end, h, m int, ambiguous bool) {
		if h > 23 || m > 59 {
			return
		}
		r := []string{fmt.Sprintf("%02d:%02d", h, m)}
		if ambiguous && h >= 1 && h <= 11 {
			r = append(r, fmt.Sprintf("%02d:%02d", h+12, m))
		}
		out = append(out, namedTime{at: at, end: end, readings: r})
	}
	// A number alone: no digit or separator right around it, and no amount.
	alone := func(start, end int) bool {
		return (start == 0 || !strings.ContainsRune("0123456789.,:€/", rune(t[start-1]))) &&
			(end == len(t) || !isDigit(t[end]) && !(strings.ContainsRune(".,:/", rune(t[end])) && end+1 < len(t) && isDigit(t[end+1]))) &&
			!moneyBefore.MatchString(t[:start]) && !moneyAfter.MatchString(t[end:])
	}
	num := func(s string) int {
		if n, ok := numberWords[s]; ok {
			return n
		}
		n, _ := strconv.Atoi(s)
		return n
	}
	// The hour before h on a 12-hour clock: "half 8" is 7:30.
	before := func(h int) int { return (h+10)%12 + 1 }
	taken := map[int]bool{}
	for _, loc := range arrival.FindAllStringSubmatchIndex(t, -1) {
		var d time.Duration
		switch {
		case loc[2] >= 0:
			n := num(t[loc[2]:loc[3]])
			if strings.HasPrefix(t[loc[4]:loc[5]], "min") {
				d = time.Duration(n) * time.Minute
			} else {
				d = time.Duration(n) * time.Hour
			}
		default:
			n := 1
			if loc[6] >= 0 {
				n = num(t[loc[6]:loc[7]])
			}
			d = time.Duration(n) * 15 * time.Minute
			if t[loc[8]:loc[9]] == "half uur" {
				d = time.Duration(n) * 30 * time.Minute
			}
		}
		a := now.Add(d)
		out = append(out, namedTime{at: loc[0], end: loc[1], arrival: &a})
		for i := loc[0]; i < loc[1]; i++ {
			taken[i] = true
		}
	}
	for _, loc := range clockTime.FindAllStringSubmatchIndex(t, -1) {
		if alone(loc[0], loc[1]) {
			taken[loc[2]] = true
			add(loc[0], loc[1], num(t[loc[2]:loc[3]]), num(t[loc[4]:loc[5]]), false)
		}
	}
	for _, loc := range halfHour.FindAllStringSubmatchIndex(t, -1) {
		if !alone(loc[6], loc[7]) {
			continue
		}
		taken[loc[6]] = true
		h, m := before(num(t[loc[6]:loc[7]])), 30
		if loc[2] >= 0 {
			// "kwart over half 8" is 7:45, "tien voor half 8" 7:20.
			n := num(t[loc[2]:loc[3]])
			if t[loc[4]:loc[5]] == "over" {
				m += n
			} else {
				m -= n
			}
		}
		add(loc[0], loc[1], h, m, true)
	}
	for _, loc := range minuteHour.FindAllStringSubmatchIndex(t, -1) {
		if taken[loc[6]] || !alone(loc[6], loc[7]) {
			continue
		}
		taken[loc[6]] = true
		h, n := num(t[loc[6]:loc[7]]), num(t[loc[2]:loc[3]])
		if t[loc[4]:loc[5]] == "over" {
			add(loc[0], loc[1], h, n, true)
		} else {
			add(loc[0], loc[1], before(h), 60-n, true)
		}
	}
	for _, loc := range omHour.FindAllStringSubmatchIndex(t, -1) {
		if taken[loc[2]] || !alone(loc[2], loc[3]) || spanAfter.MatchString(t[loc[3]:]) {
			continue
		}
		if strings.HasPrefix(t[loc[0]:], "en") && !strings.Contains(t[:loc[0]], "tussen") {
			continue
		}
		taken[loc[2]] = true
		add(loc[2], loc[3], num(t[loc[2]:loc[3]]), 0, true)
	}
	for _, loc := range uurHour.FindAllStringSubmatchIndex(t, -1) {
		if taken[loc[2]] || !alone(loc[2], loc[3]) || spanBefore.MatchString(t[:loc[2]]) || spanAfter.MatchString(t[loc[1]:]) {
			continue
		}
		add(loc[2], loc[1], num(t[loc[2]:loc[3]]), 0, true)
	}
	slices.SortFunc(out, func(a, b namedTime) int { return a.at - b.at })
	return out
}
