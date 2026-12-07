package store

import (
	"errors"
	"fmt"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

func TestNotesAreReadInEachLanguage(t *testing.T) {
	stopped := NoteOf(fmt.Errorf("search: %w", i18n.E("marktplaats.http_stopped", 403)))
	for _, tc := range []struct {
		note, nl, en, code string
	}{
		{stopped, "HTTP 403; verzoek gestopt, niets omzeild", "HTTP 403; request stopped, no bypass attempted", "marktplaats.http_stopped"},
		// Two scrapers, joined by SharedScraperStatus.
		{stopped + "; " + NoteOf(i18n.E("marktplaats.proxy_failed")),
			"HTTP 403; verzoek gestopt, niets omzeild; verzoek via de proxy van de scraper mislukt of duurde te lang",
			"HTTP 403; request stopped, no bypass attempted; request through the scraper's proxy failed or timed out", ""},
		// Written before notes, or by SQL.
		{"HTTP 403; HTTP 429", "HTTP 403; HTTP 429", "HTTP 403; HTTP 429", ""},
		{"no scraper is running; start the scraper service", "er draait geen scraper; start de scraperdienst", "no scraper is running; start the scraper service", "scraper.none_running"},
		{NoteOf(errors.New("plain")), "plain", "plain", ""},
	} {
		if nl, en, code := NoteText(i18n.NL, tc.note), NoteText(i18n.EN, tc.note), NoteCode(tc.note); nl != tc.nl || en != tc.en || code != tc.code {
			t.Errorf("%q: got %q, %q, code %q", tc.note, nl, en, code)
		}
	}
}
