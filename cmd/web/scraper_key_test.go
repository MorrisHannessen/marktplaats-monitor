package main

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"marktplaats-monitor/internal/secrets"
)

// serve refuses without the scrapers' own key, and with one the app holds
// (#137): a scraper with the app key could open every secret again.
func TestServeRefusesTheAppKeyForTheScrapers(t *testing.T) {
	key := func(fill byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{fill}, 32)) }
	for name, c := range map[string]struct{ previous, scraper, want string }{
		"no scraper key":         {"", "", "set SCRAPER_ENCRYPTION_KEY to 32 random bytes"},
		"a short scraper key":    {"", "dG9vIHNob3J0", "SCRAPER_ENCRYPTION_KEY"},
		"the app key":            {"", key('a'), "must differ from APP_ENCRYPTION_KEY"},
		"the app's previous key": {key('p'), key('p'), "must differ from APP_ENCRYPTION_KEY"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(secrets.EnvKey, key('a'))
			t.Setenv(secrets.EnvPreviousKey, c.previous)
			t.Setenv(secrets.EnvScraperKey, c.scraper)
			err := run([]string{"serve"})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("run = %v", err)
			}
		})
	}
}
