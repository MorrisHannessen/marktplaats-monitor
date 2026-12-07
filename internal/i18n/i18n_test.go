package i18n

import (
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var verb = regexp.MustCompile(`%[-+# 0]*\d*(?:\.\d+)?[a-zA-Z%]`)

// Both halves of every pair must take the same values in the same order, or
// one language would print %!s(MISSING) or drop a value.
func TestPairsTakeTheSameValues(t *testing.T) {
	if len(Keys()) == 0 {
		t.Fatal("no texts registered")
	}
	for _, key := range Keys() {
		nl, en, _ := Pair(key)
		if strings.TrimSpace(nl) == "" || strings.TrimSpace(en) == "" {
			t.Errorf("%s: empty text (nl %q, en %q)", key, nl, en)
		}
		if a, b := verb.FindAllString(nl, -1), verb.FindAllString(en, -1); !slices.Equal(a, b) {
			t.Errorf("%s: Dutch takes %v, English %v", key, a, b)
		}
	}
}

// Plurals come in pairs of keys.
func TestPluralsHaveBothForms(t *testing.T) {
	for _, key := range Keys() {
		if base, ok := strings.CutSuffix(key, ".one"); ok && !Has(base+".other") {
			t.Errorf("%s has no .other", key)
		}
		if base, ok := strings.CutSuffix(key, ".other"); ok && !Has(base+".one") {
			t.Errorf("%s has no .one", key)
		}
	}
}

// Asking for a text that doesn't exist shows its key to the user, so every key
// written out in the code must be registered. Built keys ("scam.reason."+key)
// have their own tests.
func TestEveryKeyInTheCodeExists(t *testing.T) {
	asked := regexp.MustCompile(`\bi18n\.(?:E\(|[TN]\([^,()]+, )"([^"]+)"|\bt\("([a-z]+\.[a-z_.]+)"`)
	found := 0
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, match := range asked.FindAllSubmatch(source, -1) {
				key := string(match[1]) + string(match[2])
				found++
				if !strings.HasSuffix(key, ".") && !Has(key) && !Has(key+".one") {
					t.Errorf("%s asks for %q, which has no text", path, key)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found < 100 {
		t.Errorf("found only %d keys: does the pattern still match the code?", found)
	}
}

func TestFromAcceptLanguage(t *testing.T) {
	for header, want := range map[string]Lang{
		"en-US,en;q=0.9":          EN,
		"nl-NL,nl;q=0.9,en;q=0.8": NL,
		"de-DE,en;q=0.5,nl;q=0.4": EN,
		"de-DE,nl;q=0.5,en;q=0.4": NL,
		"EN":                      EN,
		"en;q=0, nl":              NL,
	} {
		if got, ok := FromAcceptLanguage(header); !ok || got != want {
			t.Errorf("%q: got %s %v, want %s", header, got, ok, want)
		}
	}
	for _, header := range []string{"", "de-DE", "fr;q=1", "en;q=0", "en;q=abc"} {
		if got, ok := FromAcceptLanguage(header); ok {
			t.Errorf("%q: got %s, want no match", header, got)
		}
	}
}

func TestFromRequest(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/session", nil)
	if got := FromRequest(r); got != NL {
		t.Errorf("no header, no cookie: got %s", got)
	}
	r.Header.Set("Cookie", Cookie+"=en")
	if got := FromRequest(r); got != EN {
		t.Errorf("cookie en: got %s", got)
	}
	account := WithAccountLanguage(r, NL)
	if got := FromRequest(account); got != NL {
		t.Errorf("the account beats the cookie: got %s", got)
	}
	r.Header.Set("Accept-Language", "nl")
	if got := FromRequest(r); got != NL {
		t.Errorf("Accept-Language beats the cookie: got %s", got)
	}
	r.Header.Set("Accept-Language", "en")
	if got := FromRequest(WithAccountLanguage(r, NL)); got != EN {
		t.Errorf("Accept-Language beats the account: got %s", got)
	}
}

func TestErrorTranslatesWhenWritten(t *testing.T) {
	err := E("web.page_outdated")
	nl, code := Message(NL, err)
	en, _ := Message(EN, err)
	if code != "web.page_outdated" || !strings.HasPrefix(nl, "Deze pagina") || !strings.HasPrefix(en, "This page") || err.Error() != en {
		t.Errorf("got %q %q %q (code %q)", nl, en, err.Error(), code)
	}
	if text, code := Message(EN, errStr("plain")); text != "plain" || code != "" {
		t.Errorf("plain error: got %q %q", text, code)
	}
	if got := T(EN, "no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key: got %q", got)
	}
}

type errStr string

func (e errStr) Error() string { return string(e) }

func TestEuroAndDecimal(t *testing.T) {
	for _, tc := range []struct {
		cents  int64
		nl, en string
	}{{30000, "€300", "€300"}, {12550, "€125,50", "€125.50"}, {125000, "€1.250", "€1,250"}, {5, "€0,05", "€0.05"}, {-1250, "-€12,50", "-€12.50"}} {
		if got := Euro(NL, tc.cents); got != tc.nl {
			t.Errorf("Euro(NL, %d) = %q, want %q", tc.cents, got, tc.nl)
		}
		if got := Euro(EN, tc.cents); got != tc.en {
			t.Errorf("Euro(EN, %d) = %q, want %q", tc.cents, got, tc.en)
		}
	}
	if Decimal(NL, 4.83, 1) != "4,8" || Decimal(EN, 4.83, 1) != "4.8" {
		t.Error("Decimal")
	}
}
