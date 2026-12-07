package scam

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The AI's own words reach Telegram, where plain links turn clickable, and the
// web pages. Sellers write much of what the AI reads, so its answer may repeat
// a link, a phone number or a bank account in our voice (#114). The text is
// cleaned once when the answer comes in, and again when a stored check is
// read, so older checks are cleaned too. Alerts clean a seller's title, name
// and city the same way.
//
// It errs on the side of removing: a ten-digit order number starting with 0,
// or "goed.Net" written without a space, goes too.
const (
	aiSummaryRunes = 300
	aiClauseRunes  = 160
	aiClauses      = 5
	// removed is what stands where something was taken out.
	removed = "[…]"
)

var (
	// A domain needs a known top-level domain: "incl.btw", "Dr.Martens" and
	// "t.k.a." stay. A dot written out between spaces (" . ", " punt ")
	// only counts before an ending that is no Dutch word, so "op dat punt
	// de koper" stays.
	dot        = `\.`
	bracketDot = `\s*(?:\[\s*(?:\.|dot|punt)\s*\]|\(\s*(?:\.|dot|punt)\s*\))\s*`
	spacedDot  = `\s+(?:\.|dot|punt)\s+`
	label      = `[a-z0-9](?:[a-z0-9-]*[a-z0-9])?`
	topLevel   = `(?:nl|be|de|eu|com|net|org|info|biz|me|io|co|ai|dev|app|link|shop|store|site|online|xyz|top|ly|gl|to|cc|ws|uk|fr|es|it|pl|ru|cn|tk|gg|page|click|live|pay|icu|sbs|cfd|vip|cyou|rest|buzz|lol|win|bid|club|work|support|help|services|digital|tech|world)`
	plainWord  = `(?:nl|be|com|org|eu|info|io|ly|xyz|shop|online|site|app|dev|icu|sbs|cfd|cyou)`
	path       = `(?:[/?#:]\S*)?`

	links = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S*`),
		regexp.MustCompile(`(?i)\bwww(?:` + dot + `|` + bracketDot + `|` + spacedDot + `)\S*`),
		regexp.MustCompile(`(?i)\b` + label + `(?:` + dot + label + `)*` + dot + topLevel + `\b` + path),
		regexp.MustCompile(`(?i)\b` + label + `(?:(?:` + dot + `|` + bracketDot + `)` + label + `)*` + bracketDot + topLevel + `\b` + path),
		regexp.MustCompile(`(?i)\b` + label + spacedDot + plainWord + `\b` + path),
		regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b[:/]\S*`), // an IP address with a port or path
	}
	// Product names that look like a domain.
	notLinks = map[string]bool{"asp.net": true, "vb.net": true, "ado.net": true}

	emails = []*regexp.Regexp{
		regexp.MustCompile(`(?i)[a-z0-9._%+-]+(?:@|\s*\[\s*at\s*\]\s*|\s*\(\s*at\s*\)\s*)` + label + `(?:(?:` + dot + `|` + bracketDot + `|` + spacedDot + `)` + label + `)*`),
		regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+\s+at\s+` + label + `(?:(?:` + bracketDot + `|` + spacedDot + `)` + label + `)*(?:` + bracketDot + `|` + spacedDot + `)` + topLevel + `\b`),
	}
	// Dutch numbers: 06 or another 0 area code with 9 more digits, also with
	// the area code in brackets, or +31/0031; other international numbers
	// start with + or 00. Between digits: a space, or -, . or / with spaces;
	// a date and a time ("01-01-2024 10:00") have a colon and stay.
	sep    = `(?:\s*[-./]\s*|\s)?`
	phones = []*regexp.Regexp{
		regexp.MustCompile(`(?:\+|\b00)\s?\d{1,3}[\s.-]{0,3}(?:\(0\)[\s.-]{0,3})?(?:\(\d{1,4}\)[\s.-]{0,3})?\d(?:[\s.-]{0,3}\d){6,12}\b`),
		regexp.MustCompile(`\(0\d{1,3}\)` + sep + `\d(?:` + sep + `\d){5,7}\b`),
	}
	// The colon after it tells a time ("01-01-2024 10:00") from a number.
	dutchPhone = regexp.MustCompile(`\b0[1-9](?:` + sep + `\d){8}\b([^:]|$)`)
	// An IBAN: country, check digits, a bank code of 4 letters or digits,
	// then groups of digits, so the word after it stays.
	iban   = regexp.MustCompile(`(?i)\b[a-z]{2}\d{2}[\s-]?[a-z0-9]{4}(?:[\s-]?\d{4}){1,6}(?:[\s-]?\d{1,3})?\b`)
	handle = regexp.MustCompile(`(^|[^\w.%+-])@[A-Za-z0-9_]{4,32}\b`)
	spaces = regexp.MustCompile(`\s+`)
	// gaps joins removals that follow each other.
	gaps = regexp.MustCompile(`(?:\[…\]\s*){2,}`)
)

// CleanAIText takes links, email addresses, phone numbers, bank accounts and
// usernames out of a text of the AI or a seller, puts it on one line and
// cuts it at max characters. A text with nothing to take out keeps its
// spelling.
func CleanAIText(s string, max int) string {
	out := cleanOrKeep(plain(s))
	if r := []rune(out); max > 0 && len(r) > max {
		// Cut at a space when one is near, so no word is cut in two; clean
		// again, as a cut can make "x.onlineshop" into "x.online".
		cut := string(r[:max-1])
		if i := strings.LastIndexByte(cut, ' '); i > 0 && i > len(cut)-40 {
			cut = cut[:i]
		}
		out = strings.TrimSpace(cleanOrKeep(cut)) + "…"
	}
	return out
}

// cleanOrKeep is s cleaned, or s as it was when nothing had to go.
func cleanOrKeep(s string) string {
	if c, n := clean(s), normal(s); c != n {
		return c
	}
	return s
}

// normal is the NFKC form of s, in which look-alike letters are plain; the
// ellipsis stays one character, so cleaning twice changes nothing.
func normal(s string) string { return strings.ReplaceAll(norm.NFKC.String(s), "...", "…") }

// plain drops invisible format characters (zero-width spaces), makes an
// ideographic full stop a dot, and puts the text on one line.
func plain(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r == '。' || r == '｡':
			return '.'
		}
		return r
	}, s)
	return strings.TrimSpace(spaces.ReplaceAllString(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == ' ' || r == ' ' {
			return ' '
		}
		return r
	}, s), " "))
}

// clean removes what CleanAIText takes out, from the normal form of s.
func clean(s string) string {
	s = normal(s)
	for _, p := range emails {
		s = p.ReplaceAllString(s, removed)
	}
	// IBANs and phone numbers before links: their digits can look like a
	// domain's or an IP address's.
	s = iban.ReplaceAllStringFunc(s, func(m string) string {
		digits := 0
		for _, r := range m {
			if r >= '0' && r <= '9' {
				digits++
			}
		}
		if digits < 10 {
			return m // a model name with a number in it
		}
		return removed
	})
	for _, p := range phones {
		s = p.ReplaceAllString(s, removed)
	}
	s = dutchPhone.ReplaceAllString(s, removed+"${1}")
	for _, p := range links {
		s = p.ReplaceAllStringFunc(s, func(m string) string {
			if notLinks[strings.ToLower(m)] {
				return m
			}
			return removed
		})
	}
	s = handle.ReplaceAllString(s, "${1}"+removed)
	return strings.TrimSpace(gaps.ReplaceAllString(s, removed+" "))
}

// cleanClauses cleans each item, drops empty ones and trailing full stops
// (alerts join the items with "; "), and keeps at most aiClauses. It never
// returns nil.
func cleanClauses(items []string) []string {
	out := []string{}
	for _, item := range items {
		item = strings.TrimRight(CleanAIText(item, aiClauseRunes), ". ")
		if item == "" || item == removed {
			continue
		}
		out = append(out, item)
		if len(out) == aiClauses {
			break
		}
	}
	return out
}

// CleanAICheck cleans the AI's words in c: the summary, the reasons and the
// odd details.
func CleanAICheck(c AICheck) AICheck {
	c.Summary = CleanAIText(c.Summary, aiSummaryRunes)
	if c.Summary == removed {
		c.Summary = ""
	}
	c.Reasons = cleanClauses(c.Reasons)
	c.OddDetails = cleanClauses(c.OddDetails)
	return c
}
