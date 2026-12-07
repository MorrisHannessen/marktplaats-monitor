package i18n

import (
	"strconv"
	"strings"
)

// Euro writes cents as an amount in lang: "€125,50" or "€125.50". Whole euros
// have no decimals ("€300"); thousands get a separator ("€1.250" or "€1,250").
func Euro(lang Lang, cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := group(lang, strconv.FormatInt(cents/100, 10))
	if cents%100 == 0 {
		return sign + "€" + whole
	}
	return sign + "€" + whole + decimalMark(lang) + pad2(cents%100)
}

// Decimal writes f with the given number of decimals and lang's decimal mark:
// "4,8" or "4.8".
func Decimal(lang Lang, f float64, decimals int) string {
	s := strconv.FormatFloat(f, 'f', decimals, 64)
	if lang == NL {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

func decimalMark(lang Lang) string {
	if lang == EN {
		return "."
	}
	return ","
}

// group puts a thousands separator in a string of digits.
func group(lang Lang, digits string) string {
	sep := "."
	if lang == EN {
		sep = ","
	}
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + sep + digits[i:]
	}
	return digits
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}
