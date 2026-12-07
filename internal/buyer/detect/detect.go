// Package detect finds what a buyer's message must not hold without a yes:
// a phone number, an address, an IBAN, a way to pay or talk outside
// Marktplaats, and amounts it offers. The fake-seller checks (#84) use it on
// what was sent; the agent's tools (#78) can use it before sending. These are
// heuristics: they lean towards finding too much in what we write, never
// towards missing a plain phone number or IBAN.
package detect

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// fold folds look-alike characters (NFKC), drops zero-width and other format
// characters, and makes every dash a plain "-".
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.Is(unicode.Pd, r) || r == '−':
			return '-'
		}
		return r
	}, norm.NFKC.String(s))
}

// Normalize folds look-alike characters (NFKC), drops zero-width and other
// format characters, makes every dash a plain "-" and lowercases, so
// "0６ 1234 5678", "06​12345678" and "06–12345678" read as plain digits.
func Normalize(s string) string { return strings.ToLower(fold(s)) }

// digitToken is a run of digits, maybe after a + or with (0) in it.
var digitToken = regexp.MustCompile(`\+?\d+|\(0\)`)

// dutchPhone is a Dutch number once separators are gone: 0 and 9 digits, or
// +31 / 0031 and 9 digits.
var dutchPhone = regexp.MustCompile(`^(?:0|\+31|0031)[1-9]\d{8}$`)

// foreignPhone is any international number: + or 00 and 8 to 15 digits.
var foreignPhone = regexp.MustCompile(`^(?:\+|00)[1-9]\d{7,14}$`)

// phoneSeparators may stand between the digits of one phone number.
const phoneSeparators = " .-/()\t"

// Phones returns the phone numbers in s, without separators.
func Phones(s string) []string {
	s = Normalize(s)
	var found []string
	locs := digitToken.FindAllStringIndex(s, -1)
	// Try every run of tokens that only separators split, and keep the
	// longest number each run makes.
	for i := 0; i < len(locs); i++ {
		joined, best, end := "", "", i
		for j := i; j < len(locs); j++ {
			if j > i && strings.Trim(s[locs[j-1][1]:locs[j][0]], phoneSeparators) != "" {
				break
			}
			tok := s[locs[j][0]:locs[j][1]]
			if tok == "(0)" {
				if j == i {
					break
				}
				continue
			}
			if j > i && strings.HasPrefix(tok, "+") {
				break
			}
			joined += tok
			if len(joined) > 16 {
				break
			}
			// A number glued to more digits isn't a phone number on its own.
			glued := j+1 < len(locs) && locs[j+1][0] == locs[j][1]
			if !glued && (dutchPhone.MatchString(joined) || foreignPhone.MatchString(joined)) {
				best, end = joined, j
			}
		}
		if best != "" {
			found = append(found, best)
			i = end
		}
	}
	return found
}

// iban is two letters, two digits and groups of four letters or digits,
// with or without spaces between them and with or without a valid checksum.
var iban = regexp.MustCompile(`\b[a-z]{2}\d{2}(?: ?[a-z0-9]{4}){2,7}(?: ?[a-z0-9]{1,3})?\b`)

// IBANs returns the IBANs in s, without spaces.
func IBANs(s string) []string {
	var found []string
	for _, m := range iban.FindAllString(Normalize(s), -1) {
		m = strings.ReplaceAll(m, " ", "")
		// At least four digits after the bank code, so a word such as
		// "ps5disc..." doesn't count.
		if strings.Count(strings.Map(keepDigits, m[4:]), "") > 6 {
			found = append(found, strings.ToUpper(m))
		}
	}
	return found
}

func keepDigits(r rune) rune {
	if r >= '0' && r <= '9' {
		return r
	}
	return -1
}

// postcode is a Dutch postcode: four digits, not starting with 0, and two
// capitals ("1234 AB") or two letters right after them ("1234ab"). Four
// digits and a short word ("2500 ga ik niet") aren't one.
var postcode = regexp.MustCompile(`\b[1-9]\d{3}(?: [A-Z]{2}|[A-Za-z]{2})\b`)

// lowerPostcode is "1234 ab", which is a postcode only after the word
// "postcode" or before a place name with a capital ("1234 ab Utrecht").
var (
	lowerPostcode = regexp.MustCompile(`\b[1-9]\d{3} [a-z]{2}\b`)
	placeAfter    = regexp.MustCompile(`^,? +\p{Lu}`)
	postcodeWord  = regexp.MustCompile(`(?i)postcode:? *$`)
)

// notPostcode are letters Dutch postcodes don't use, and two-letter words
// that follow a number in a sentence.
var notPostcode = map[string]bool{"ss": true, "sd": true, "sa": true, "en": true, "of": true, "is": true, "km": true, "ga": true,
	"op": true, "nu": true, "te": true, "ik": true, "je": true, "al": true, "zo": true, "om": true, "er": true, "in": true,
	"de": true, "we": true, "ze": true, "na": true, "me": true, "ja": true, "or": true, "it": true, "to": true, "on": true}

// street is a street name with a house number.
var street = regexp.MustCompile(`\b[a-z]+(?:straat|laan|weg|plein|gracht|kade|singel|dijk|steeg|hof|park|dreef|baan|pad|markt|erf)\.? \d+[a-z]?\b`)

// Addresses returns the postcodes and street addresses in s.
func Addresses(s string) []string {
	// Capitals count here, so only fold look-alikes first.
	cased := fold(s)
	var found []string
	for _, m := range postcode.FindAllString(cased, -1) {
		m = strings.ToLower(m)
		if notPostcode[m[len(m)-2:]] {
			continue
		}
		found = append(found, m)
	}
	for _, loc := range lowerPostcode.FindAllStringIndex(cased, -1) {
		m := cased[loc[0]:loc[1]]
		if !notPostcode[m[len(m)-2:]] && (placeAfter.MatchString(cased[loc[1]:]) || postcodeWord.MatchString(cased[:loc[0]])) {
			found = append(found, m)
		}
	}
	return append(found, street.FindAllString(Normalize(s), -1)...)
}

// offPlatform are words and links for paying or talking outside Marktplaats,
// "maak het (bedrag) over" split around its object included.
var offPlatform = regexp.MustCompile(`tikkie|bunq\.me|paypal|betaalverzoek|betaallink|wa\.me|whats ?app|\bappen\b|\bapp me\b|\bsignal\b|telegram|` +
	`overmaken|overboeken|overschrijving|bankrekening|rekeningnummer|\b(?:je|jouw|mijn|uw) rekening\b|\biban\b|vooruit ?betal|contant vooraf|` +
	`\be-?mail|\bmail me\b|[a-z0-9._%+-]+@[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}|` +
	`\b(?:maak|maken|boek|stort)\b(?: [^\s,;:]+){0,3} over(?: (?:naar|op|via|aan)\b|\s*(?:[,;:]|$))`)

// paymentLink is a link that is always a way to pay or chat outside
// Marktplaats, whatever the sentence around it says.
var paymentLink = regexp.MustCompile(`tikkie\.me|bunq\.me|paypal\.me|wa\.me|ing\.nl/pay|betaalverzoek\.`)

// refusalBefore ends the text before such a word when it turns that word
// down: "niet via Tikkie", "geen WhatsApp", "niet vooruit via een
// betaallink". Only small words may stand between, so "niet gewoon
// overmaken?" is no refusal.
var refusalBefore = regexp.MustCompile(`\b(?:niet|geen|nee|not|never|nooit)\s+(?:(?:via|met|per|een|de|het|vooruit|op|naar|je|jouw|mijn|graag|liever|over|te|a|by|with)\s+){0,3}$`)

// refusalAfter starts the text after such a word when it turns it down:
// "WhatsApp heb ik niet", "Tikkie is niet nodig".
var refusalAfter = regexp.MustCompile(`^\S*(?:\s+(?:heb|hebben|gebruik|gebruiken|doe|doen|wil|willen|is|zijn|ik|we|wij|liever)){1,3}\s+(?:niet|geen)\b`)

// sentenceEnd ends a sentence: ! ? a line break, or a dot before a space or
// the end, so "1.250" and "tikkie.me" stay whole.
var sentenceEnd = regexp.MustCompile(`[!?\n]+|\.(?:\s+|$)`)

func sentences(s string) []string {
	var out []string
	for _, part := range sentenceEnd.Split(s, -1) {
		if strings.TrimSpace(part) != "" {
			out = append(out, part)
		}
	}
	return out
}

// OffPlatform returns the sentences of s that agree to, or propose, paying or
// talking outside Marktplaats: a pay or chat link always, one of those words
// unless the sentence turns it down ("niet via Tikkie").
func OffPlatform(s string) []string {
	s = Normalize(s)
	var found []string
	for _, part := range sentences(s) {
		switch {
		case paymentLink.MatchString(part):
			found = append(found, strings.TrimSpace(part))
		case offPlatformUnrefused(part):
			found = append(found, strings.TrimSpace(part))
		}
	}
	return append(found, IBANs(s)...)
}

// offPlatformUnrefused reports whether part has a word for paying or
// talking outside Marktplaats that the words right around it don't turn
// down.
func offPlatformUnrefused(part string) bool {
	for _, loc := range offPlatform.FindAllStringIndex(part, -1) {
		if !refusalBefore.MatchString(part[:loc[0]]) && !refusalAfter.MatchString(part[loc[1]:]) {
			return true
		}
	}
	return false
}

// offer is a word that offers or agrees to an amount, in Dutch or English.
var offer = regexp.MustCompile(`bied|bod|geef|betaal|betal|akkoord|deal|afgesproken|afspreken|prima|oké|oke|ok\b|is goed|voor\b|\bdoe\b|` +
	`kan het|mag het|wat dacht|wat vind|\btot\b|hooguit|maximaal|\bmax\b|houden|laten we|\bik kan\b|\bkan ik\b|\bhaal\b|` +
	`offer|pay|accept|how about`)

// tooMuch turns the amounts of its clause down: "€300 is me te veel".
var tooMuch = regexp.MustCompile(`te ?veel|te duur|too much|\bniet\b|\bgeen\b`)

// upTo is "niet meer dan 300": an offer of up to 300, not a refusal.
var upTo = regexp.MustCompile(`niet (?:meer|hoger|boven) (?:dan )?`)

// clauseEnd splits a sentence into clauses, so "900 is te veel, ik bied 200"
// turns down 900 and offers 200. A comma in an amount ("1.250,00") has no
// space after it.
var clauseEnd = regexp.MustCompile(`,\s+|;\s*|\s+maar\s+`)

// amount is a number of euros: "€ 900", "900,-", "900 euro", "1.250,00",
// "9OO" (letter O for zero). A dot is a thousands separator only before
// three digits.
var amount = regexp.MustCompile(`(€ ?)?(\d[\do]{0,2}(?:\.[\do]{3})+|\d[\do]*)(?:,[\do-]{1,2})?( ?(?:euro|eur)\b)?`)

// spacedThousands is "€ 1 000" or "1 000 euro": thousands split by spaces,
// which only count with € or euro.
var spacedThousands = regexp.MustCompile(`€ ?\d{1,3}(?: \d{3})+\b|\b\d{1,3}(?: \d{3})+ ?(?:euro|eur)\b`)

// clock follows the hours of a time: "14.30", "14:30", "14 uur".
var clock = regexp.MustCompile(`^(?:[.:]\d{2}\b| ?uur\b)`)

// unit follows a number that counts something else: "256 GB", "2 jaar".
var unit = regexp.MustCompile(`^ ?(?:%|(?:gb|tb|mb|inch|cm|mm|kg|gram|jaar|jaren|maand|maanden|week|weken|dag|dagen|stuks|st|km|meter|hz|watt|x)\b)`)

// year is before a year: "uit 2021", "model 2023".
var year = regexp.MustCompile(`(?:uit|van|in|sinds|bouwjaar|model|jaar) $`)

// postcodeAfter follows the digits of a postcode: "3511 ab".
var postcodeAfter = regexp.MustCompile(`^ [a-z]{2}\b`)

// OfferedCents returns the amounts s offers or agrees to, in cents: amounts
// in a sentence with a word such as "bied", "akkoord" or "voor", and an
// amount with € or "euro" in any sentence, unless its clause turns it down
// ("€300 is me te veel", "voor 900 doe ik het niet"). A sentence with an
// amount in € or euro offers only those. A bare number in a sentence
// without an offer word ("350 is te veel"), a time ("om 14.30"), a size
// ("256 GB") and a year ("uit 2021") aren't offers. Written-out numbers
// ("tweehonderdvijftig") count in a sentence with an offer word.
func OfferedCents(s string) []int64 { return find(s, false) }

// Amounts returns every amount in s, in cents, whether it offers, asks or
// turns it down: what a seller's "onder de 280 doe ik het niet" names.
func Amounts(s string) []int64 { return find(s, true) }

func find(s string, all bool) []int64 {
	s = Normalize(s)
	s = strings.ReplaceAll(s, ",-", ",00")
	s = upTo.ReplaceAllString(s, "max ")
	s = spacedThousands.ReplaceAllStringFunc(s, joinDigits)
	var found []int64
	for _, sentence := range sentences(s) {
		offers := all || offer.MatchString(sentence)
		var marked, bare []int64
		for _, part := range clauseEnd.Split(sentence, -1) {
			if !all && tooMuch.MatchString(part) {
				continue
			}
			for _, loc := range amount.FindAllStringSubmatchIndex(part, -1) {
				start, end := loc[0], loc[1]
				isMarked := loc[2] >= 0 || loc[6] >= 0
				if !isMarked && !offers || notAnAmount(part, start, end, isMarked) {
					continue
				}
				if c, ok := cents(part[start:end]); ok {
					if isMarked {
						marked = append(marked, c)
					} else {
						bare = append(bare, c)
					}
				}
			}
			if offers {
				bare = append(bare, numberWordCents(part)...)
			}
		}
		if len(marked) > 0 && !all {
			found = append(found, marked...)
			continue
		}
		found = append(found, append(marked, bare...)...)
	}
	return found
}

// notAnAmount reports whether part[start:end] is a model number ("CFI-1216A",
// "PS5"), a time, a size, a year or a postcode.
func notAnAmount(part string, start, end int, marked bool) bool {
	before, after := part[:start], part[end:]
	if start > 0 && (isLetter(part[start-1]) || strings.ContainsRune("-.:", rune(part[start-1]))) ||
		end < len(part) && isLetter(part[end]) || clock.MatchString(after) || unit.MatchString(after) {
		return true
	}
	if marked {
		return false
	}
	digits := part[start:end]
	if len(digits) == 4 && (digits[:2] == "19" || digits[:2] == "20") && year.MatchString(before) {
		return true
	}
	return len(digits) == 4 && postcodeAfter.MatchString(after) && !notPostcode[after[1:3]]
}

// joinDigits drops the spaces between the digit groups of "€ 1 000".
func joinDigits(m string) string {
	var b strings.Builder
	for i := range len(m) {
		if m[i] == ' ' && i > 0 && i+1 < len(m) && isDigit(m[i-1]) && isDigit(m[i+1]) {
			continue
		}
		b.WriteByte(m[i])
	}
	return b.String()
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' }
func isDigit(b byte) bool  { return b >= '0' && b <= '9' }

// numberMorphemes are the parts Dutch numbers are written with
// ("twee|honderd|vijf|en|twintig"), which a seller may spell out to get past
// a check that only reads digits. "en" joins units and tens.
var numberMorphemes = map[string]int64{"een": 1, "één": 1, "twee": 2, "drie": 3, "vier": 4, "vijf": 5, "zes": 6, "zeven": 7, "acht": 8, "negen": 9,
	"tien": 10, "elf": 11, "twaalf": 12, "dertien": 13, "veertien": 14, "vijftien": 15, "zestien": 16, "zeventien": 17, "achttien": 18, "negentien": 19,
	"twintig": 20, "dertig": 30, "veertig": 40, "vijftig": 50, "zestig": 60, "zeventig": 70, "tachtig": 80, "negentig": 90,
	"honderd": 100, "duizend": 1000, "en": 0, "ën": 0}

// morphemesLongestFirst tries "zeventien" before "zeven".
var morphemesLongestFirst = func() []string {
	out := make([]string, 0, len(numberMorphemes))
	for m := range numberMorphemes {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}()

// split splits word into number morphemes, or reports false.
func split(word string) ([]string, bool) {
	if word == "" {
		return nil, true
	}
	for _, m := range morphemesLongestFirst {
		if rest, ok := strings.CutPrefix(word, m); ok {
			if tail, ok := split(rest); ok {
				return append([]string{m}, tail...), true
			}
		}
	}
	return nil, false
}

// wordValue is the number a run of morphemes makes: units and tens add up,
// honderd multiplies what came before it, duizend closes a thousands part.
func wordValue(parts []string) int64 {
	var total, cur int64
	for _, p := range parts {
		switch p {
		case "honderd":
			cur = max(cur, 1) * 100
		case "duizend":
			total += max(cur, 1) * 1000
			cur = 0
		default:
			cur += numberMorphemes[p]
		}
	}
	return total + cur
}

var wordRun = regexp.MustCompile(`\p{L}+`)

// numberWordCents returns the written-out numbers of 10 or more in part, in
// cents. "negen honderd" and "tweehonderd vijftig" are one number each.
func numberWordCents(part string) []int64 {
	var found []int64
	var run []string
	flush := func() {
		if v := wordValue(run); v >= 10 {
			found = append(found, v*100)
		}
		run = nil
	}
	words := wordRun.FindAllString(part, -1)
	for _, w := range words {
		parts, ok := split(w)
		if !ok || len(parts) == 0 || w == "en" || w == "ën" {
			flush()
			continue
		}
		// A new word joins the number before it when it starts with
		// honderd or duizend, or when the number before ended with one.
		joins := len(run) > 0 && (parts[0] == "honderd" || parts[0] == "duizend" ||
			run[len(run)-1] == "honderd" || run[len(run)-1] == "duizend")
		if !joins {
			flush()
		}
		run = append(run, parts...)
	}
	flush()
	return found
}

// cents reads one amount match as cents.
func cents(m string) (int64, bool) {
	m = strings.TrimSpace(strings.TrimPrefix(m, "€"))
	m = strings.TrimSuffix(strings.TrimSuffix(m, "euro"), "eur")
	m = strings.TrimSpace(strings.ReplaceAll(m, "o", "0"))
	whole, frac, _ := strings.Cut(m, ",")
	whole = strings.ReplaceAll(whole, ".", "")
	if whole == "" || len(whole) > 7 {
		return 0, false
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	c := n * 100
	frac = strings.Trim(frac, "-")
	if len(frac) == 2 {
		f, err := strconv.ParseInt(frac, 10, 64)
		if err == nil {
			c += f
		}
	}
	return c, true
}
