package store

import (
	"errors"
	"fmt"
	"strings"

	"marktplaats-monitor/internal/i18n"
)

// A note is a message kept in Postgres and shown later, to whoever reads it,
// in their language: why the last check of a watch failed, why the scrapers
// stopped, why a price check failed. It holds the key and values of an
// *i18n.Error; any other error is kept as its text, as every message was
// before notes (those rows are shown as they are). Notes joined with "; ",
// as SharedScraperStatus joins those of several scrapers, read as one.
const (
	notePrefix = "i18n:"
	noteSep    = "\x1f"
)

// NoteOf returns how err is kept: the *i18n.Error in its chain, if any, as
// its key and values; otherwise err.Error().
func NoteOf(err error) string {
	var e *i18n.Error
	if !errors.As(err, &e) {
		return err.Error()
	}
	parts := []string{notePrefix + e.Key}
	for _, arg := range e.Args {
		parts = append(parts, fmt.Sprint(arg))
	}
	return strings.Join(parts, noteSep)
}

// Older rows and texts written by SQL: what they mean.
var plainNotes = map[string]string{
	"no scraper is running; start the scraper service":                        "scraper.none_running",
	"Marktplaats search failed. Check the source status and try again later.": "scraper.price_check_failed",
	"The scraper stopped before the search finished. Try again.":              "scraper.price_check_stopped",
	"No scraper was free to search Marktplaats. Try again later.":             "scraper.price_check_no_scraper",
	// Why a seller message draft was cancelled.
	"Cancelled by you":         "messaging.cancelled_by_you",
	"Product settings changed": "messaging.settings_changed",
	"Product archived":         "messaging.product_archived",
	"Account disconnected":     "messaging.account_disconnected",
}

// noteError returns the *i18n.Error a note holds, if any.
func noteError(note string) (*i18n.Error, bool) {
	if key, ok := plainNotes[note]; ok {
		return i18n.E(key), true
	}
	rest, ok := strings.CutPrefix(note, notePrefix)
	if !ok {
		return nil, false
	}
	fields := strings.Split(rest, noteSep)
	args := make([]any, len(fields)-1)
	for i, field := range fields[1:] {
		args[i] = field
	}
	return i18n.E(fields[0], args...), true
}

// NoteText returns note in lang.
func NoteText(lang i18n.Lang, note string) string {
	if key, ok := plainNotes[note]; ok {
		return i18n.T(lang, key)
	}
	parts := strings.Split(note, "; ")
	for i, part := range parts {
		if e, ok := noteError(part); ok {
			parts[i] = e.Text(lang)
		}
	}
	return strings.Join(parts, "; ")
}

// NoteCode returns the key of a note, or "" for a note that is only text or
// several notes joined.
func NoteCode(note string) string {
	if key, ok := plainNotes[note]; ok {
		return key
	}
	if e, ok := noteError(note); ok && !strings.Contains(note, "; ") {
		return e.Key
	}
	return ""
}

// Note is a note as a value of an *i18n.Error, such as the stop reason in
// "The monitor is stopped: %s". web.apiError writes it in the language of the
// request; elsewhere (logs) it reads as English.
type Note string

func (n Note) String() string { return NoteText(i18n.EN, string(n)) }
