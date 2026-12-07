package main

import (
	"strings"
	"testing"
)

// A scraper needs its own key, and never reads the app key (#137): with it and
// without its own, it refuses; a bad app key next to its own doesn't stop it
// (it gets as far as the databases).
func TestRunRefusesWithoutAKey(t *testing.T) {
	short := "dG9vIHNob3J0"
	good := "c2NyYXBlcnMga2V5IG9mIDMyIHJhbmRvbSBieXRlcyE="
	for _, command := range []string{"run", "once"} {
		for name, tc := range map[string]struct{ scraper, app, says string }{
			"no key":                    {"", "", "set SCRAPER_ENCRYPTION_KEY to 32 random bytes"},
			"a short key":               {short, "", "set SCRAPER_ENCRYPTION_KEY to 32 random bytes"},
			"only the app key":          {"", good, "set SCRAPER_ENCRYPTION_KEY to 32 random bytes"},
			"its key and a bad app key": {good, short, "set DATABASE_URL and MONGO_URL"},
		} {
			t.Run(command+" with "+name, func(t *testing.T) {
				t.Setenv("SCRAPER_ENCRYPTION_KEY", tc.scraper)
				t.Setenv("APP_ENCRYPTION_KEY", tc.app)
				t.Setenv("APP_ENCRYPTION_KEY_PREVIOUS", "")
				t.Setenv("DATABASE_URL", "")
				t.Setenv("MONGO_URL", "")
				t.Setenv("PROXY_URL", "")
				err := run([]string{command})
				if err == nil || !strings.Contains(err.Error(), tc.says) {
					t.Fatalf("run = %v", err)
				}
			})
		}
	}
}

// A scraper handed an app key says which one it ignores.
func TestWarnAboutAppKey(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"none":         {map[string]string{}, ""},
		"the key":      {map[string]string{"APP_ENCRYPTION_KEY": "x"}, "APP_ENCRYPTION_KEY"},
		"the previous": {map[string]string{"APP_ENCRYPTION_KEY_PREVIOUS": "x"}, "APP_ENCRYPTION_KEY_PREVIOUS"},
		"both":         {map[string]string{"APP_ENCRYPTION_KEY": "x", "APP_ENCRYPTION_KEY_PREVIOUS": "y"}, "APP_ENCRYPTION_KEY APP_ENCRYPTION_KEY_PREVIOUS"},
	} {
		t.Run(name, func(t *testing.T) {
			got := warnAboutAppKey(func(k string) string { return tc.env[k] })
			if strings.Join(got, " ") != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
