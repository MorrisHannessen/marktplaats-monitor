package deals

import (
	"slices"
	"strings"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/marktplaats"
)

// Related products are separate purchase intents. A query for a controller may
// accept controllers, but not controller cases. Apply this to every watch, not
// just the console families for which we can also estimate comparable prices.
// Each kind has a key: an admin can switch a kind off (config.DealRules).
type AccessoryKind struct {
	Key, Pattern string
	// Words: the admin's own words, matched between non-letters as the
	// other word lists are, so "étui" or "usb-c" can match.
	Words []string
}

var AccessoryKinds = []AccessoryKind{
	{Key: "games", Pattern: `games?|spel|spellen|spelletjes|videogames?|software|dlc|downloadcodes?`},
	{Key: "controllers", Pattern: `controllers?|dualsense|dualshock|joy[ -]?cons?|gamepads?`},
	{Key: "cases", Pattern: `hoes(?:jes?)?|hoezen|covers?|cases?|sleeves?|tas(?:sen)?|fietstas(?:sen)?|bags?|etuis?`},
	{Key: "protectors", Pattern: `screenprotectors?|schermprotectors?|protectors?|beschermglas`},
	{Key: "chargers", Pattern: `opladers?|laders?|chargers?|laadstations?|charging|adapters?|voeding(?:en)?`},
	{Key: "cables", Pattern: `kabels?|cables?|snoeren?`},
	{Key: "batteries", Pattern: `accu['’]?s?|batter(?:y|ies|ij|ijen)`},
	{Key: "stands", Pattern: `docks?|dockingstations?|standaards?|stands?|houders?|mounts?|beugels?`},
	{Key: "headsets", Pattern: `headsets?|koptelefoons?|earbuds?|oortjes`},
	{Key: "boxes", Pattern: `doos|dozen|box|boxes|verpakking(?:en)?|packaging`},
	{Key: "disc_drive", Pattern: `disc\s*drive|disk\s*drive`},
	{Key: "skins", Pattern: `portal|faceplates?|skins?|stickers?`},
	{Key: "wheels", Pattern: `stuur|sturen|steering|racing\s*wheel`},
	{Key: "lenses", Pattern: `lenzen|lens|objectie(?:f|ven)|lensdop(?:pen)?`},
	{Key: "filters", Pattern: `filters?|stofzuigerzak(?:ken)?|borstels?|opzetstuk(?:ken)?|mondstuk(?:ken)?`},
	{Key: "remotes", Pattern: `afstandsbediening(?:en)?|remotes?`},
	{Key: "straps", Pattern: `bandjes?|polsband(?:en)?|straps?|watch\s*bands?`},
	{Key: "keyboards", Pattern: `toetsenbord(?:en)?|keyboards?|muis|muizen|mouse|trackpads?`},
	{Key: "parts", Pattern: `onderdelen|parts?|vervangingsonderdelen|replacement|reparatiesets?`},
	{Key: "manuals", Pattern: `handleiding(?:en)?|manuals?|instructieboekjes?`},
	{Key: "accessories", Pattern: `accessoires?|accessor(?:y|ies)|toebehoren`},
}

// accessoryKinds are the kinds that leave a listing out under rules: the
// kinds that are on, and the admin's own words as one more kind.
func accessoryKinds(rules config.DealRules) []AccessoryKind {
	kinds := make([]AccessoryKind, 0, len(AccessoryKinds)+1)
	for _, kind := range AccessoryKinds {
		if !slices.Contains(rules.AccessoriesOff, kind.Key) {
			kinds = append(kinds, kind)
		}
	}
	if words := wordsPattern(rules.AccessoryWords); words != "" {
		kinds = append(kinds, AccessoryKind{Key: "words", Pattern: words, Words: rules.AccessoryWords})
	}
	return kinds
}

func hasProductKind(text, kind string) bool { return marktplaats.HasPattern(text, `\b(?:`+kind+`)\b`) }

// kindIn says whether text names the kind.
func kindIn(text string, kind AccessoryKind) bool {
	if kind.Words != nil {
		return hasWords(text, kind.Words)
	}
	return hasProductKind(text, kind.Pattern)
}

func RequestsRelatedProduct(query string) bool {
	for _, kind := range AccessoryKinds {
		if hasProductKind(query, kind.Pattern) {
			return true
		}
	}
	return false
}

// Inspect the thing before an inclusion clause. A PS5 with games is a console;
// games with a PS5 mentioned later are not clear evidence of a console offer.
func listingSubject(title, query string) string {
	for _, span := range marktplaats.CachedRegexp(`\b(met|with|inclusief|incl\.?|including|bundel|bundle|zonder|without|en|and)\b|[+&]`).FindAllStringIndex(title, -1) {
		marker := title[span[0]:span[1]]
		// Conjunctions can be part of a product name, e.g. Bang & Olufsen.
		inQuery := queryInTitle(query, marker)
		if marker == "+" || marker == "&" {
			inQuery = strings.Contains(query, marker)
		}
		if !inQuery {
			return strings.TrimSpace(title[:span[0]])
		}
	}
	return strings.TrimSpace(title)
}

func queryInTitle(title, query string) bool {
	words := marktplaats.CachedRegexp(`[\pL\pN]+`).FindAllString(query, -1)
	if len(words) == 0 {
		return false
	}
	for _, word := range words {
		if !marktplaats.HasPattern(title, `(?:^|[^\pL\pN])`+word+`(?:$|[^\pL\pN])`) {
			return false
		}
	}
	return true
}

// looseSubject is the price checker's reading of a subject: asides in
// brackets, and for a console the bundle counts after its name, don't name
// the thing for sale. "PS5 Slim (model CFI-2016B)", "PS5 (nieuw in doos)" and
// "PS5 Slim 1 controller" are consoles; "PS5 controller" and "2 DualSense
// controllers PS5" stay controllers.
func looseSubject(subject, family string) string {
	subject = marktplaats.CachedRegexp(`\([^)]*\)`).ReplaceAllString(subject, " ")
	if family == "" {
		return strings.TrimSpace(subject)
	}
	console := marktplaats.CachedRegexp(consolePatterns[family]).FindStringIndex(subject)
	if console == nil {
		return strings.TrimSpace(subject)
	}
	head, tail := subject[:console[1]], subject[console[1]:]
	tail = marktplaats.CachedRegexp(`\b\d+\s*(?:x\s*)?(?:[\pL'’]+\s+){0,3}(?:controllers?|controler|dualsense|dualshock|games?|spellen|spelletjes)\b`).ReplaceAllString(tail, " ")
	return strings.TrimSpace(head + tail)
}

// A platform name is also printed on every game. Require a recognizable
// hardware title; unknown names go to review without maintaining a game-title
// blacklist. Explicit console wording permits special-edition hardware names.
// loose also lets through numbers and words sellers add about the state,
// firmware or edition of the console, for the price checker: "Zo goed als
// nieuw", "Firmware 13.60", "30th Anniversary Edition", "1TB SSD".
func clearConsoleSubject(subject, family string, loose bool) bool {
	if marktplaats.HasPattern(subject, `\b(consoles?|spelcomputers?|gameconsole)\b`) {
		return true
	}
	text := marktplaats.CachedRegexp(consolePatterns[family]).ReplaceAllString(subject, " ")
	text = marktplaats.CachedRegexp(`\b(?:\d+(?:[.,]\d+)?\s*(?:tb|gb)|cfi[ -]?\d+[a-z]?)\b`).ReplaceAllString(text, " ")
	text = marktplaats.CachedRegexp(`\b(?:slim|pro|digital|digitale|disc|disk|cd|blu.?ray|edition|editie|original|origineel|originele|fat|phat|oled|lite|v1|v2|s|x|2|`+
		`nintendo|sony|microsoft|playstation|ps5|ps4|wit|witte|white|zwart|zwarte|black|rood|rode|red|blauw|blauwe|blue|grijs|grijze|grey|gray|neon|`+
		`gebruikt|used|nieuw|nieuwe|new|gloednieuw|gloednieuwe|brand|geseald|sealed|ongeopend|ongebruikt|refurbished|gereviseerd|`+
		`werkend|werkende|working|perfect|goed|goede|staat|conditie|condition|als|like|zeer|zgan|nette|netjes|mooi|mooie|`+
		`compleet|complete|compleetpakket|set|te|koop|aangeboden|sale|boxed|doosverpakt)\b`).ReplaceAllString(text, " ")
	if loose {
		text = marktplaats.CachedRegexp(`\b\d+(?:[.,]\d+)*(?:th|ste|e)?\b`).ReplaceAllString(text, " ")
		text = marktplaats.CachedRegexp(`\b(?:zo|zeer|nette|net|zeernette|nieuwstaat|topstaat|top|absolute|absoluut|in|nieuwe|gesealde|gesealed|verzegeld|verzegelde|perfect|nu|ophalen|verzenden|`+
			`digitaal|editie|versie|model|anniversary|limited|special|ssd|4k|hdr|firmware|fw|jailbreak|jailbreakable|mogelijk|`+
			`lees|aub|beschrijving|extra|extras|extra['’]s|garantie|bon)\b`).ReplaceAllString(text, " ")
	}
	return !marktplaats.HasPattern(text, `[\pL\pN]`)
}

// mismatch is why a listing is not the product: the key of the warning
// (texts_deals.go), "" for none, and for an accessory the kind that left it
// out (with the admin's own words that matched, for that kind).
type mismatch struct {
	reason, kind string
	words        []string
}

// onlyKind matches "alleen een hoesje" and the like in a description.
func onlyKind(body string, kind AccessoryKind) bool {
	const only = `\b(?:alleen|only|uitsluitend)\s+(?:(?:een|a|an|de|the|het|losse|los)\s+){0,2}`
	if kind.Words != nil {
		return ruleRegexp(only + kind.Pattern + `(?:$|[^\pL\pN])`).MatchString(body)
	}
	return marktplaats.HasPattern(body, only+`(?:`+kind.Pattern+`)\b`)
}

// Return an explainable product mismatch separately from price/condition
// eligibility so previously saved unrelated items can leave the shortlist
// without erasing saved history for the actual product. kinds are the
// accessory kinds that are on; a kind an admin switched off may name a
// console's listing too ("PS5 DualSense controller" with controllers off).
func productMismatch(title, body, query, family string, loose bool, kinds []AccessoryKind) mismatch {
	subject := listingSubject(title, query)
	if loose {
		subject = looseSubject(subject, family)
	}
	if family != "" {
		if ConsoleFamily(subject) != family {
			return mismatch{reason: "deals.warning.console_not_main"}
		}
	} else if !queryInTitle(subject, query) {
		return mismatch{reason: "deals.warning.product_not_main"}
	}

	// The product name after 'for' or 'compatible with' describes compatibility,
	// not the object for sale. Do not penalize searches explicitly for accessories.
	if !RequestsRelatedProduct(query) {
		beforeCompatibility := marktplaats.CachedRegexp(`\b(voor|for|geschikt voor|compatible with|compatibel met|passend op|past op)\b`).Split(subject, 2)
		if len(beforeCompatibility) > 1 {
			matches := queryInTitle(beforeCompatibility[0], query)
			if family != "" {
				matches = ConsoleFamily(beforeCompatibility[0]) == family
			}
			if !matches {
				return mismatch{reason: "deals.warning.compatibility_only"}
			}
		}
	}

	// Packaging mentioned as a condition is not an empty-box offer.
	kindText := marktplaats.CachedRegexp(`\b(?:nieuw|new|sealed|geseald|ongeopend)?\s*in\s+(?:de |the |originele |original )?(?:doos|box|verpakking)\b`).ReplaceAllString(subject, " ")
	matched := func(kind AccessoryKind, text string) []string {
		if kind.Words == nil {
			return nil
		}
		return WordHits(text, kind.Words)
	}
	for _, kind := range kinds {
		if !kindIn(query, kind) && kindIn(kindText, kind) {
			return mismatch{"deals.warning.related_main", kind.Key, matched(kind, kindText)}
		}
		if !kindIn(query, kind) && onlyKind(body, kind) {
			return mismatch{"deals.warning.related_only", kind.Key, matched(kind, body)}
		}
	}
	if family != "" {
		consoleText := kindText
		for _, kind := range AccessoryKinds {
			if !slices.ContainsFunc(kinds, func(on AccessoryKind) bool { return on.Key == kind.Key }) {
				consoleText = marktplaats.CachedRegexp(`\b(?:`+kind.Pattern+`)\b`).ReplaceAllString(consoleText, " ")
			}
		}
		if !clearConsoleSubject(consoleText, family, loose) {
			return mismatch{reason: "deals.warning.game_or_accessory"}
		}
	}

	// An explicit exclusion wins over an otherwise plausible title or bundle.
	target := strings.Join(marktplaats.CachedRegexp(`[\pL\pN]+`).FindAllString(query, -1), `[\s-]+`)
	if family != "" {
		target = `(?:` + consolePatterns[family] + `|consoles?|spelcomputer)`
	}
	if target != "" && marktplaats.HasPattern(title+" "+body, `\b(?:zonder|without|exclusief|excluding)\s+(?:de |the |een |a )?(?:`+target+`)\b|\b(?:`+target+`)\s+(?:is |wordt )?(?:niet inbegrepen|niet meegeleverd|not included|niet te koop|not for sale)\b`) {
		return mismatch{reason: "deals.warning.not_included"}
	}
	return mismatch{}
}
