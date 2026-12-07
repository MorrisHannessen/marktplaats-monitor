// Package i18n holds every text the server shows a user, in Dutch and in
// English, and picks the language of a request.
//
// Texts are registered as pairs, Dutch first, in the texts_*.go files of this
// package, one file per part of the app. A pair can't miss a language, and a
// test checks that both halves take the same values. A text with values uses
// fmt verbs (%s, %d, %v); plurals are two keys, "<key>.one" and "<key>.other",
// read with N.
//
// Errors a user can see are *Error values: a key and its values, translated
// only when they are written to a response (web.apiError) in the language of
// that request. So code deeper down never needs to know the language.
package i18n

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// Lang is a language the app is written in.
type Lang string

const (
	NL Lang = "nl"
	EN Lang = "en"
)

// Default is the language when nothing asks for another one.
const Default = NL

// Cookie remembers the language a visitor picked with the switch.
const Cookie = "lang"

// Parse returns the language for "nl" or "en", in any case.
func Parse(s string) (Lang, bool) {
	switch Lang(strings.ToLower(strings.TrimSpace(s))) {
	case NL:
		return NL, true
	case EN:
		return EN, true
	}
	return Default, false
}

// Locale is the BCP 47 tag for dates and amounts: nl-NL or en-GB.
func (l Lang) Locale() string {
	if l == EN {
		return "en-GB"
	}
	return "nl-NL"
}

// FromAcceptLanguage returns the language an Accept-Language header prefers
// most, out of Dutch and English. ok is false when it names neither.
func FromAcceptLanguage(header string) (Lang, bool) {
	best, bestQ := Default, 0.0
	for _, part := range strings.Split(header, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, found := strings.CutPrefix(strings.TrimSpace(params), "q="); found {
			parsed, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = parsed
		}
		primary, _, _ := strings.Cut(tag, "-")
		lang, known := Parse(primary)
		if known && q > bestQ {
			best, bestQ = lang, q
		}
	}
	return best, bestQ > 0
}

type accountLanguageKey struct{}

// WithAccountLanguage records the language of the request's signed-in account.
func WithAccountLanguage(r *http.Request, lang Lang) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), accountLanguageKey{}, lang))
}

// FromRequest is the language of an API request: the Accept-Language header,
// which the app sets to its page's language, then the signed-in account's
// language (MCP and scripts send no header), then the language cookie, then
// Dutch.
func FromRequest(r *http.Request) Lang {
	if lang, ok := FromAcceptLanguage(r.Header.Get("Accept-Language")); ok {
		return lang
	}
	if lang, ok := r.Context().Value(accountLanguageKey{}).(Lang); ok {
		return lang
	}
	if c, err := r.Cookie(Cookie); err == nil {
		if lang, ok := Parse(c.Value); ok {
			return lang
		}
	}
	return Default
}

var texts = map[string][2]string{}

// register adds pairs of texts, Dutch first. A key registered twice panics at
// startup, so two parts of the app can't silently share one.
func register(pairs map[string][2]string) bool {
	for key, pair := range pairs {
		if _, dup := texts[key]; dup {
			panic("i18n: text " + key + " registered twice")
		}
		texts[key] = pair
	}
	return true
}

// T returns the text for key in lang, with args filled in. An unknown key
// returns the key itself, so a mistake shows up instead of an empty string.
// Texts are fmt formats, so %% is a percent sign, also without args.
func T(lang Lang, key string, args ...any) string {
	pair, ok := texts[key]
	if !ok {
		return key
	}
	text := pair[0]
	if lang == EN {
		text = pair[1]
	}
	if len(args) == 0 {
		return strings.ReplaceAll(text, "%%", "%")
	}
	return fmt.Sprintf(text, args...)
}

// N returns "<key>.one" when n is 1 and "<key>.other" otherwise. n is not
// passed on by itself: put it in args where the text needs it.
func N(lang Lang, key string, n int, args ...any) string {
	if n == 1 {
		return T(lang, key+".one", args...)
	}
	return T(lang, key+".other", args...)
}

// Has reports whether key is a registered text.
func Has(key string) bool {
	_, ok := texts[key]
	return ok
}

// Keys returns every registered key, sorted. For tests.
func Keys() []string {
	keys := make([]string, 0, len(texts))
	for key := range texts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Pair returns the Dutch and English text of key. For tests.
func Pair(key string) (nl, en string, ok bool) {
	pair, ok := texts[key]
	return pair[0], pair[1], ok
}

// Error is an error a user can see: the key of its text, with values. Its
// Error() is the English text, for logs; responses translate it with Text.
type Error struct {
	Key  string
	Args []any
}

// E returns the *Error for key with args. key must be registered.
func E(key string, args ...any) *Error { return &Error{Key: key, Args: args} }

func (e *Error) Error() string { return T(EN, e.Key, e.Args...) }

// Text returns the error in lang.
func (e *Error) Text(lang Lang) string { return T(lang, e.Key, e.Args...) }

// Message returns the text and the code of err in lang: the *Error in its
// chain, if any. For any other error it returns err.Error() and code "".
func Message(lang Lang, err error) (text, code string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Text(lang), e.Key
	}
	return err.Error(), ""
}
