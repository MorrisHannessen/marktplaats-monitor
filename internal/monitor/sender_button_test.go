package monitor

import "testing"

// Only a plain Marktplaats https link goes in a URL button (#79); anything
// else stays a link in the alert's text.
func TestButtonURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://www.marktplaats.nl/v/games/m79":     true,
		"https://marktplaats.nl/v/games/m79":         true,
		"https://link.marktplaats.nl/m79?x=1":        true,
		"http://www.marktplaats.nl/v/games/m79":      false,
		"https://www.marktplaats.nl.example.com/m79": false,
		"https://evilmarktplaats.nl/m79":             false,
		"https://user@www.marktplaats.nl/m79":        false,
		"https://www.marktplaats.nl:8443/m79":        false,
		"https://www.marktplaats.nl/v/%zz":           false,
		"":                                           false,
		"/v/games/m79":                               false,
		"javascript:alert(1)":                        false,
	} {
		if got := buttonURL(raw); got != want {
			t.Errorf("%q: %t, want %t", raw, got, want)
		}
	}
}
