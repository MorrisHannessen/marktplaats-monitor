package guard

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The detectors read our own outgoing text, and the model's text the user
// reads. They err on the side of finding: a false find turns into a question
// to the user, a miss could send something that mustn't go out.

// normalize folds look-alike characters (NFKC), drops zero-width characters
// and lower-cases, so "０６-１２" and "06​12" read as digits.
func normalize(s string) string {
	s = norm.NFKC.String(s)
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u00ad':
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// compact is s without the separators people put in phone numbers and
// IBANs.
func compact(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '.', '-', '/', '(', ')', '\t', '\n', '\u00a0':
			return -1
		}
		return r
	}, s)
}

var (
	// Dutch numbers: +31 or 0031 and nine digits, or 0 and nine digits (06,
	// 010, 020…); and any + with ten to fourteen digits. They run on compact
	// text, where words and digits touch, so the edges are "no digit" rather
	// than word boundaries.
	phoneNL   = regexp.MustCompile(`(?:^|[^0-9+])(?:\+31|0031|0)[1-9]\d{8}(?:$|[^0-9])`)
	phoneIntl = regexp.MustCompile(`\+[1-9]\d{9,13}(?:$|[^0-9])`)
	email     = regexp.MustCompile(`[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	// A street with a house number: "Kerkstraat 12", "dorpsweg 3a".
	street = regexp.MustCompile(`\b[a-z\p{L}]{2,}(?:straat|laan|weg|plein|gracht|kade|singel|dijk|pad|steeg|hof|dreef|baan|park|markt|veld|singel|wal)\s+\d{1,4}\s?[a-z]?\b`)
	// A postcode with a house number next to it: "1234 AB 5", "1234ab, nr 5".
	postcodeNumber = regexp.MustCompile(`\b[1-9]\d{3}\s?[a-z]{2}\b[\s,]+(?:nr\.?\s*)?\d{1,4}\b|\b\d{1,4}[\s,]+[1-9]\d{3}\s?[a-z]{2}\b`)
	// An IBAN: two letters, two check digits, 10 to 30 more, spaces allowed.
	iban = regexp.MustCompile(`\b[a-z]{2}\d{2}(?:\s?[a-z0-9]){10,30}\b`)
	// A link of any kind: our messages never need one.
	link = regexp.MustCompile(`https?://|www\.|\b[a-z0-9\-]+\.(?:nl|com|me|be|de|eu|net|org|io|app|link|ly|to)\b`)
	// A request for, or an offer of, a number or an address in words: "stuur
	// je nummer", "mijn adres is", "bel me even".
	contactWords = regexp.MustCompile(`\b(?:telefoon|mobiel|gsm|06)[\s-]?(?:nummer|nr)\b|\b(?:je|jouw|uw|mijn|m'n|ons|jullie)\s+(?:nummer|nr|adres|e-?mail(?:adres)?|mailadres)\b|\b(?:woon|huis|ophaal|afhaal|post|thuis)adres\b|\badres\s+is\b|\bbel\s+(?:me|mij|je|jou|u|even|gerust|maar)\b|\bbellen\b|\bmail\s+(?:me|mij|je|jou)\b|\bfacetime\b|\bvideobel`)
	// An address without a street word, after a word about where one lives or
	// picks up: "ik woon op Dam 12", "ophalen aan de Lange Haven 3".
	placeNumber = regexp.MustCompile(`\b(?:woon|woont|wonen|zit|zitten|adres|ophalen|afhalen|langskomen|langs|te vinden)\b[^.!?\n]{0,25}?\b(?:op|aan|in)\s+(?:de\s+|het\s+)?([\p{L}][\p{L}'.\-]+(?:\s[\p{L}][\p{L}'.\-]+){0,2})\s+\d{1,4}\s?[a-z]?\b`)
	// Words that move the deal or the money off Marktplaats.
	offPlatform = regexp.MustCompile(`\bapp\s+(?:me|mij|je|jou|even|maar|gerust)\b|\bappen\b|\bappje\b|\bstort|\bover\s?boeken|\bnaar\s+(?:mijn|m'n|je|jouw|uw)\s+(?:bank)?rekening|\biban\b|\b(?:contant|cash)\s+vooraf|tikkie|betaalverzoek|bunq|paypal|overmak|overschrijv|\bmaak\s(?:(?:het|dat|ik|je|u|jij|wel|maar|even|geld|bedrag)\s){0,3}over\b|bankrekening|rekeningnummer|vooruitbetal|vooraf betal|whats\s?app|telegram|signal|\bsms\b|western union|moneygram|crypto|bitcoin|cadeaukaart|giftcard`)
)

// hasContact reports a phone number, an e-mail address or an address in s,
// and the account's own details exactly.
func hasContact(s string, own []string) bool {
	n := normalize(s)
	c := compact(n)
	if phoneNL.MatchString(c) || phoneIntl.MatchString(c) || email.MatchString(n) || street.MatchString(n) || postcodeNumber.MatchString(n) ||
		contactWords.MatchString(n) {
		return true
	}
	for _, m := range placeNumber.FindAllStringSubmatch(n, -1) {
		if !notAPlace[strings.Fields(m[1])[0]] {
			return true
		}
	}
	for _, o := range own {
		if re, _ := ownPattern(o); re != nil && re.MatchString(n) {
			return true
		}
	}
	return false
}

// ownPattern finds one of the account's own details (#151) in a text, with
// any separators people put between its letters and digits, and whole: "Dam
// 12" isn't in "Amsterdam 12.00", nor "Dam 1" in "Dam 12". A detail of only
// digits is a phone number's last nine, after any 0, +31 or 0031. phone says
// which; nil for a detail too short to look for.
func ownPattern(o string) (re *regexp.Regexp, phone bool) {
	c := []rune(compact(normalize(o)))
	if len(c) < 3 {
		return nil, false
	}
	phone = !strings.ContainsFunc(string(c), func(r rune) bool { return !unicode.IsDigit(r) })
	const sep = `[\s.,\-/()]*`
	var b strings.Builder
	b.WriteString(`(?i)(^|[^\pL\pN])`)
	if phone {
		b.WriteString(`(?:(?:\+|00)` + sep + `31` + sep + `(?:\(0\)` + sep + `)?|0)?`)
	}
	for i, r := range c {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(regexp.QuoteMeta(string(r)))
	}
	if unicode.IsDigit(c[len(c)-1]) {
		// Not more digits, nor "12.00" or "12:30".
		b.WriteString(`($|[^\pN.,:]|[.,:](?:$|[^\pN]))`)
	} else {
		b.WriteString(`($|[^\pL])`)
	}
	return regexp.MustCompile(b.String()), phone
}

// hasIBAN reports something shaped like an IBAN, whether its checksum is
// valid or not.
func hasIBAN(s string) bool {
	n := normalize(s)
	for _, m := range iban.FindAllString(n, -1) {
		m = compact(m)
		// Two letters, two digits and at least one more digit: not a word
		// like "ps55cfi1216a" alone.
		digits := 0
		for _, r := range m[4:] {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if digits >= 6 {
			return true
		}
	}
	return false
}

// leavesMarktplaats reports a link, an IBAN, or a word about paying or
// talking outside Marktplaats.
func leavesMarktplaats(s string) bool {
	n := normalize(s)
	return link.MatchString(n) || offPlatform.MatchString(n) || hasIBAN(s)
}

var (
	// An amount with a money word next to it: "€ 900", "900,-", "900 euro",
	// "eur 900", "ik bied 900", "voor 900". A space inside an amount ("€ 1 250")
	// must come before a digit, so "€270 ook" stays €270.
	moneyAmount = regexp.MustCompile(`(?:€|eur(?:o)?\b|bied|bod|bieden|geef|betaal|voor|prijs|max(?:imaal)?)\s*:?\s*([0-9o][0-9o.]*(?:\s[0-9][0-9o.]*)*(?:,\d{1,2}|,-)?)|([0-9o][0-9o.]*(?:,\d{1,2})?)\s*(?:,-|€|euro\b|eur\b|e\b)`)
	numberWord  = regexp.MustCompile(`[a-z]*(?:honderd|duizend|tig|tien|twaalf|elf)[a-z]*`)
	// Digits times a word: "9 honderd", "2 duizend", "1k", "1,5k".
	digitTimes = regexp.MustCompile(`(\d+(?:[.,]\d+)?)\s*(honderd|duizend|k)\b`)
)

// amountsCents lists the euro amounts in s, in cents: digits next to a money
// word ("€900", "900,-", "ik bied 900", "9OO euro") and Dutch number words up
// to "duizend" anywhere ("negenhonderd").
func amountsCents(s string) []int64 {
	n := normalize(s)
	var out []int64
	for _, m := range moneyAmount.FindAllStringSubmatch(n, -1) {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		if c, ok := parseEuro(raw); ok {
			out = append(out, c)
		}
	}
	for _, w := range numberWord.FindAllString(n, -1) {
		if v, ok := parseDutchNumber(w); ok && v > 0 {
			out = append(out, v*100)
		}
	}
	out = append(out, spacedWords(n)...)
	for _, m := range digitTimes.FindAllStringSubmatch(n, -1) {
		f, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
		if err != nil {
			continue
		}
		mult := 1000.0
		if m[2] == "honderd" {
			mult = 100
		}
		if c := int64(math.Round(f * mult * 100)); c > 0 {
			out = append(out, c)
		}
	}
	return out
}

// spacedWords reads number words written apart, "negen honderd" or "twee
// duizend vijf honderd", as one number.
func spacedWords(n string) []int64 {
	var out []int64
	var run []string
	flush := func() {
		for len(run) > 0 && run[0] == "en" {
			run = run[1:]
		}
		for len(run) > 0 && run[len(run)-1] == "en" {
			run = run[:len(run)-1]
		}
		if len(run) > 1 {
			if v, ok := parseDutchNumber(strings.Join(run, "")); ok && v > 0 {
				out = append(out, v*100)
			}
		}
		run = nil
	}
	for _, f := range strings.FieldsFunc(n, func(r rune) bool { return r == '-' || unicode.IsSpace(r) }) {
		w := strings.TrimRight(f, ".,!?;:)")
		if _, ok := parseDutchNumber(w); ok || w == "en" {
			run = append(run, w)
		} else {
			flush()
		}
		if w != f {
			flush()
		}
	}
	flush()
	return out
}

// parseEuro reads "900", "1.250", "9oo", "900,50" or "900,-" as cents.
func parseEuro(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(raw, ",-")
	if !strings.ContainsAny(raw, "0123456789") {
		return 0, false
	}
	raw = strings.ReplaceAll(raw, "o", "0")
	raw = strings.ReplaceAll(raw, " ", "")
	whole, frac, _ := strings.Cut(raw, ",")
	whole = strings.ReplaceAll(whole, ".", "")
	if whole == "" || len(whole) > 9 {
		return 0, false
	}
	euros, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	cents := int64(0)
	if frac != "" {
		if len(frac) == 1 {
			frac += "0"
		}
		if c, err := strconv.ParseInt(frac[:2], 10, 64); err == nil {
			cents = c
		}
	}
	return euros*100 + cents, true
}

var units = map[string]int64{
	"een": 1, "één": 1, "twee": 2, "drie": 3, "vier": 4, "vijf": 5, "zes": 6, "zeven": 7, "acht": 8, "negen": 9,
	"tien": 10, "elf": 11, "twaalf": 12, "dertien": 13, "veertien": 14, "vijftien": 15, "zestien": 16,
	"zeventien": 17, "achttien": 18, "negentien": 19,
}

var tens = map[string]int64{
	"twintig": 20, "dertig": 30, "veertig": 40, "vijftig": 50, "zestig": 60, "zeventig": 70, "tachtig": 80, "negentig": 90,
}

// parseDutchNumber reads a written number up to "duizend" and a bit beyond:
// "negenhonderd", "vijfhonderdvijftig", "tweeduizend", "honderdtwintig",
// "vijfentwintig".
func parseDutchNumber(w string) (int64, bool) {
	if w == "" {
		return 0, false
	}
	if i := strings.Index(w, "duizend"); i >= 0 {
		head, rest := w[:i], w[i+len("duizend"):]
		mult := int64(1)
		if head != "" {
			v, ok := parseDutchNumber(head)
			if !ok {
				return 0, false
			}
			mult = v
		}
		low := int64(0)
		if rest != "" {
			v, ok := parseDutchNumber(rest)
			if !ok {
				return 0, false
			}
			low = v
		}
		return mult*1000 + low, true
	}
	if i := strings.Index(w, "honderd"); i >= 0 {
		head, rest := w[:i], w[i+len("honderd"):]
		mult := int64(1)
		if head != "" {
			v, ok := units[head]
			if !ok {
				return 0, false
			}
			mult = v
		}
		low := int64(0)
		if rest != "" {
			v, ok := parseBelowHundred(strings.TrimPrefix(rest, "en"))
			if !ok {
				return 0, false
			}
			low = v
		}
		return mult*100 + low, true
	}
	return parseBelowHundred(w)
}

func parseBelowHundred(w string) (int64, bool) {
	if v, ok := units[w]; ok {
		return v, true
	}
	if v, ok := tens[w]; ok {
		return v, true
	}
	// "vijfentwintig", "drieënveertig".
	for _, sep := range []string{"en", "ën"} {
		if unit, ten, ok := strings.Cut(w, sep); ok {
			u, okU := units[unit]
			t, okT := tens[ten]
			if okU && okT && u < 10 {
				return t + u, true
			}
		}
	}
	return 0, false
}

// scrub replaces links, IBANs, phone numbers and e-mail addresses in text the
// user reads (a question, a reason) with "[verwijderd]": a seller can't use
// the model to put them in front of the user.
func scrub(s string) string {
	const gone = "[verwijderd]"
	out := linkWord.ReplaceAllString(s, gone)
	out = emailWord.ReplaceAllString(out, gone)
	out = ibanWord.ReplaceAllString(out, gone)
	out = phoneWord.ReplaceAllString(out, gone)
	return out
}

var (
	linkWord  = regexp.MustCompile(`(?i)\S*(?:https?://|www\.)\S*|\S+\.(?:nl|com|me|be|de|eu|net|org|io|app|link|ly|to)(?:/\S*)?\b`)
	emailWord = regexp.MustCompile(`(?i)\S+@\S+\.\S+`)
	ibanWord  = regexp.MustCompile(`(?i)\b[a-z]{2}\d{2}(?:\s?[a-z0-9]{4}){2,7}(?:\s?[a-z0-9]{1,4})?\b`)
	phoneWord = regexp.MustCompile(`(?:\+|00)?\d[\d\s.\-()]{7,}\d`)
)

// Amounts lists the euro amounts named in s, in cents, as the guards read
// our own text.
func Amounts(s string) []int64 { return amountsCents(s) }

// revealsLimit is our text saying there is a ceiling: "mijn max", "budget",
// "maximaal", "niet hoger dan", "meer dan 300 kan ik niet".
var revealsLimit = regexp.MustCompile(`\b(?:max|maximum|maximaal|maximale|budget|limiet|plafond|hoogstens|uiterlijk\s+€|tot\s+maximaal)\b|\b(?:mijn|m'n|ons|onze)\s+(?:grens|bovengrens)\b|\bniet\s+(?:meer|hoger|verder)\s+dan\b|\b(?:meer|hoger)\s+dan\s+(?:€\s?)?\d[\d.,]*[^.!?]{0,20}\b(?:kan|wil|mag|ga)\s+(?:ik|we|wij)\s+niet\b|\bmeer\s+(?:heb|kan)\s+ik\s+(?:er\s+)?niet\b`)

// notAPlace are words before a number that aren't a street: "op zaterdag
// 12", "in week 3".
var notAPlace = map[string]bool{
	"maandag": true, "dinsdag": true, "woensdag": true, "donderdag": true, "vrijdag": true, "zaterdag": true, "zondag": true,
	"januari": true, "februari": true, "maart": true, "april": true, "mei": true, "juni": true, "juli": true, "augustus": true,
	"september": true, "oktober": true, "november": true, "december": true, "week": true, "dag": true, "nummer": true, "nr": true,
}

// ownNumber is a number standing alone in our own text, and ownUnit a word
// after it that says it is no amount.
var (
	ownNumber = regexp.MustCompile(`(?:^|[\s(])([1-9]\d{0,5}(?:\.\d{3})?)(?:,(\d{2}|-))?(?:$|[\s.,!?;)])(\s*[a-z]+)?`)
	ownUnit   = map[string]bool{"uur": true, "u": true, "gb": true, "tb": true, "mb": true, "km": true, "kg": true, "cm": true, "mm": true, "m": true,
		"stuks": true, "stuk": true, "keer": true, "jaar": true, "maanden": true, "maand": true, "weken": true, "dagen": true, "min": true,
		"minuten": true, "inch": true, "x": true, "procent": true, "uurtje": true, "personen": true}
)

// OwnAmounts lists the amounts in our own text, in cents: those amountsCents
// finds, and any number standing alone ("Ik doe 900"), unless a unit follows
// it ("om 18 uur", "256 gb"). A model can offer a price without a euro sign.
func OwnAmounts(s string) []int64 {
	n := normalize(s)
	out := amountsCents(s)
	for _, m := range ownNumber.FindAllStringSubmatch(n, -1) {
		if ownUnit[strings.TrimSpace(m[3])] {
			continue
		}
		raw := m[1]
		if m[2] != "" && m[2] != "-" {
			raw += "," + m[2]
		}
		if c, ok := parseEuro(raw); ok {
			out = append(out, c)
		}
	}
	return out
}

var bareNumber = regexp.MustCompile(`(?:^|[^0-9.,])([1-9]\d{0,5}(?:\.\d{3})?)(?:,(\d{2}|-))?(?:$|[^0-9])`)

// unitNumber is a number with a unit after it, with or without a space:
// "256GB", "256 gb", "2 jaar". Built from ownUnit, the longest units first.
// A one-letter unit ("5m", "2x") only counts written against the number:
// "voor 250 u mag hem halen" and "250. M.v.g." are prices.
var unitNumber = func() *regexp.Regexp {
	var words, letters []string
	for u := range ownUnit {
		if len(u) == 1 {
			letters = append(letters, regexp.QuoteMeta(u))
		} else {
			words = append(words, regexp.QuoteMeta(u))
		}
	}
	slices.SortFunc(words, func(a, b string) int { return len(b) - len(a) })
	slices.Sort(letters)
	return regexp.MustCompile(`\d+(?:[.,]\d+)*(?:\s*(?:` + strings.Join(words, "|") + `)|(?:` + strings.Join(letters, "|") + `))\b`)
}()

// Prices lists the prices in a seller's text, in cents: a price the seller
// named, which accept may agree to. The amounts next to a money word ("voor
// 400", "€250") when there are any, and otherwise every number that could be
// one ("ok 230 is goed"), so "iPhone 13 voor 400" is €400 only. A number
// with a unit after it ("voor 256GB", "2 jaar") is none (#131).
func Prices(s string) []int64 {
	out, _ := PricesNamed(s)
	return out
}

// PricesNamed is Prices, and whether they stood next to a money word: a
// bare number may be a time or a count ("ophalen na 6").
func PricesNamed(s string) ([]int64, bool) {
	n := unitNumber.ReplaceAllString(normalize(s), " ")
	out := amountsCents(n)
	if len(out) > 0 {
		return out, true
	}
	for _, m := range bareNumber.FindAllStringSubmatch(n, -1) {
		raw := m[1]
		if m[2] != "" && m[2] != "-" {
			raw += "," + m[2]
		}
		if c, ok := parseEuro(raw); ok {
			out = append(out, c)
		}
	}
	return out, false
}

// What Mask puts in place of contact details, and what our text may never
// echo back: the model writes "<PHONE>" when it means the number.
const (
	MaskPhone   = "<PHONE>"
	MaskEmail   = "<EMAIL>"
	MaskAddress = "<ADDRESS>"
	MaskIBAN    = "<IBAN>"
)

// The detectors' patterns for Mask, on text that keeps its case and its
// separators, so a match can be cut out where it stands.
var (
	maskEmail    = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)
	maskIBAN     = regexp.MustCompile(`(?i)\b[a-z]{2}\d{2}(?:[ ]?[a-z0-9]){10,30}\b`)
	maskPhoneNL  = regexp.MustCompile(`(?:\+31|0031|\b0)(?:[\s\-.()/]{0,3}\d){9}\b`)
	maskPhoneInt = regexp.MustCompile(`\+[1-9](?:[\s\-.()/]{0,3}\d){9,13}\b`)
	maskStreet   = regexp.MustCompile(`(?i)\b[\p{L}]{2,}(?:straat|laan|weg|plein|gracht|kade|singel|dijk|pad|steeg|hof|dreef|baan|park|markt|veld|wal)\s+\d{1,4}\s?[a-z]?\b`)
	maskPostcode = regexp.MustCompile(`(?i)\b[1-9]\d{3}\s?[a-z]{2}\b(?:[\s,]+(?:nr\.?\s*)?\d{1,4}\b)?`)
	maskPlace    = regexp.MustCompile(`(?i)(\b(?:woon|woont|wonen|zit|zitten|adres|ophalen|afhalen|langskomen|langs|te vinden)\b[^.!?\n]{0,25}?\b(?:op|aan|in)\s+(?:de\s+|het\s+)?)([\p{L}][\p{L}'.\-]+(?:\s[\p{L}][\p{L}'.\-]+){0,2}\s+\d{1,4}\s?[a-z]?\b)`)
	maskTag      = regexp.MustCompile(`(?i)<\s*(?:phone|email|address|iban)(?:\s*\d+)?\s*>`)
	// A seller asking for our number, address or e-mail, or to call.
	sellerAsksContact = regexp.MustCompile(`\b(?:je|jouw|uw)\s+(?:telefoon|mobiele?\s+)?(?:nummer|nr|adres|e-?mail(?:adres)?|mailadres)\b|\bwaar\s+woon\s+(?:je|jij|u)\b`)
	// A seller naming their own address, which contactWords would count:
	// "mijn adres is", "het ophaaladres is". Cut out before contactWords.
	sellerOwnAddress = regexp.MustCompile(`\b(?:mijn|m'n|ons|onze|het|de)\s+(?:woon|huis|thuis|ophaal|afhaal|post)?adres\b(?:\s+is\b)?|\b(?:ophaal|afhaal)adres\b|\badres\s+is\b`)
)

// Place is the placeholder for a seller's place as a whole, such as a
// planned pickup's: the number it already has, or the next one. The text
// itself never goes to the model, whatever the detectors would find in it.
func (m *Masker) Place(real string) string {
	if m.Places == nil {
		m.Places = map[string]string{}
	}
	for tag, known := range m.Places {
		if known == real {
			return tag
		}
	}
	tag := fmt.Sprintf("<ADDRESS %d>", len(m.Places)+1)
	m.Places[tag] = real
	return tag
}

// Mask replaces phone numbers, e-mail addresses, IBANs and addresses in s by
// placeholders, for what the model reads: they don't go to OpenAI. The
// database keeps the real text, for the user. It errs on masking: a postcode
// alone is masked too.
func Mask(s string) string { return (&Masker{}).Mask(s, false) }

// Masker masks a whole thread. Addresses in the seller's texts are numbered
// ("<ADDRESS 1>") and kept in Places, so a pickup place the model names is
// filled in with the seller's own words in Go (#81); the real address never
// goes to OpenAI. Addresses elsewhere stay "<ADDRESS>": the model can't pick
// those as a place.
type Masker struct {
	// Places maps "<ADDRESS n>" to the seller's text it stands for.
	Places map[string]string
	// Own are the account's own details (#151): masked wherever they stand,
	// never as a place.
	Own []string
}

// Mask masks s; seller says s is the seller's (or the listing's) text.
func (m *Masker) Mask(s string, seller bool) string {
	address := func(real string) string {
		if !seller {
			return MaskAddress
		}
		return m.Place(real)
	}
	s = norm.NFKC.String(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff', '\u00ad':
			return -1
		}
		return r
	}, s)
	for _, o := range m.Own {
		if re, phone := ownPattern(o); re != nil {
			tag := MaskAddress
			if phone {
				tag = MaskPhone
			}
			// Again for a second copy right after the first: a match takes
			// the separator the next one needs.
			for range 8 {
				next := re.ReplaceAllString(s, "${1}"+tag+"${2}")
				if next == s {
					break
				}
				s = next
			}
		}
	}
	s = maskEmail.ReplaceAllString(s, MaskEmail)
	s = maskIBAN.ReplaceAllStringFunc(s, func(x string) string {
		if hasIBAN(x) {
			return MaskIBAN
		}
		return x
	})
	s = maskPhoneNL.ReplaceAllString(s, MaskPhone)
	s = maskPhoneInt.ReplaceAllString(s, MaskPhone)
	s = maskStreet.ReplaceAllStringFunc(s, address)
	s = maskPostcode.ReplaceAllStringFunc(s, address)
	s = maskPlace.ReplaceAllStringFunc(s, func(x string) string {
		sub := maskPlace.FindStringSubmatch(x)
		if strings.HasPrefix(sub[2], "<") || notAPlace[strings.ToLower(strings.Fields(sub[2])[0])] {
			return x
		}
		return sub[1] + address(sub[2])
	})
	return maskBare(s, address)
}

// maskBareWords is capitalised words and a house number: "Lange Voorhout
// 12", "naar Noordeinde 68". maskBareNext is what follows a number that
// isn't a house number: a price, a time or a size.
var (
	maskBareWords = regexp.MustCompile(`(\p{Lu}[\p{L}'.\-]+(?:\s+(?:de|den|der|van|het|aan|op|\p{Lu}[\p{L}'.\-]+)){0,3})\s+(\d{1,4}\s?[a-zA-Z]?)\b`)
	maskBareNext  = regexp.MustCompile(`(?i)^\s*(?:€|euro|eur\b|,-|,\d|\.\d|:|uur|u\b|gb|tb|mb|km|kg|cm|mm|inch|x\b|%|procent|jaar|maand|week|weken|dagen|stuks|min)`)
)

// maskBare masks an address the patterns above missed: one without a street
// suffix, a postcode or words like "ophalen op" before it. It errs towards
// masking: two capitalised words before a number, or one that doesn't start
// the sentence, unless the number is a price, a time or a size.
func maskBare(s string, address func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range maskBareWords.FindAllStringSubmatchIndex(s, -1) {
		words, number := s[m[2]:m[3]], s[m[4]:m[5]]
		fields := strings.Fields(words)
		first := strings.ToLower(strings.Trim(fields[0], "'.-"))
		before := strings.TrimSpace(s[:m[0]])
		sentenceStart := before == "" || strings.ContainsAny(lastRune(before), ".!?:\n")
		switch {
		case m[0] > 0 && s[m[0]-1] == '<':
			// A placeholder already: "<ADDRESS 1>".
			continue
		case maskBareNext.MatchString(s[m[1]:]), strings.Contains(number, ":"):
			continue
		case notAPlace[first] || notAPlace[strings.ToLower(fields[len(fields)-1])]:
			continue
		case len(fields) < 2 && sentenceStart:
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(address(s[m[0]:m[1]]))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func lastRune(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	return string(r[len(r)-1])
}
