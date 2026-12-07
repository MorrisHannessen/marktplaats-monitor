package web

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// The homepage asks one question: what do you want to find cheap? trackPrompt
// turns the answer, e.g. "Mac mini M4 under €400", into a search query and an
// optional target price.
var (
	promptPrice = regexp.MustCompile(`(?i)\s*(?:(?:for|voor|under|below|less than|max(?:imaal|imum)?|up to|tot|onder|beneden|<)\s*){0,2}(?:€\s*(\d{1,6}(?:[.,]\d{1,2})?)|(\d{1,6}(?:[.,]\d{1,2})?)\s*(?:€|(?:euros?|eur)\b))`)
	promptLead  = regexp.MustCompile(`(?i)^\s*(?:(?:please|pls)\s+)?(?:(?:i\s+(?:want|need)(?:\s+to\s+(?:find|buy|track))?|i'm\s+looking\s+for|looking\s+for|find(?:\s+me)?|track|search(?:\s+for)?|ik\s+zoek|zoek(?:\s+naar)?|vind)\s+)?(?:(?:a|an|the|een|de|het)\s+)?`)
	promptCheap = regexp.MustCompile(`(?i)\b(?:(?:for\s+)?(?:really\s+|super\s+|very\s+)?cheap(?:ly)?|goedkoop|goedkope|(?:a\s+)?good\s+deal(?:\s+on)?|bargain)\b`)
	spaces      = regexp.MustCompile(`\s+`)
)

func trackPrompt(prompt string) (string, *marktplaats.Money, error) {
	var price *marktplaats.Money
	if m := promptPrice.FindStringSubmatch(prompt); m != nil {
		amount := m[1] + m[2]
		if euros, err := strconv.ParseFloat(strings.ReplaceAll(amount, ",", "."), 64); err == nil && euros >= 1 {
			cents := marktplaats.Money(euros*100 + 0.5)
			price = &cents
		}
		prompt = strings.Replace(prompt, m[0], " ", 1)
	}
	query := promptCheap.ReplaceAllString(promptLead.ReplaceAllString(prompt, ""), " ")
	query = strings.Trim(spaces.ReplaceAllString(query, " "), " .,!?-")
	if query == "" {
		return "", nil, i18n.E("track.empty")
	}
	if utf8.RuneCountInString(query) > 100 {
		return "", nil, i18n.E("track.too_long")
	}
	return query, price, nil
}

func registerTrackRoute(rt *routes, fleet *monitor.Fleet) {
	rt.user("POST /api/track", func(w http.ResponseWriter, r *http.Request, account store.Account) {
		var in struct {
			Prompt string `json:"prompt"`
			// The product this one replaces (#15).
			Replace *monitor.Replace `json:"replace"`
		}
		if !readBody(w, r, &in) {
			return
		}
		query, price, err := trackPrompt(in.Prompt)
		if err != nil {
			apiError(w, r, 400, err)
			return
		}
		cfg := config.DefaultConfig()
		cfg.Search.Query = query
		cfg.Notifications.MaxPrice = price
		if price != nil {
			ready, err := fleet.Primary.Store.Queries.UserHasAlertChat(r.Context(), account.ID)
			cfg.Notifications.Enabled = err == nil && ready
		}
		view, err := fleet.CreateFor(cfg, account, in.Replace)
		if err != nil {
			watchError(w, r, fleet, account, err)
			return
		}
		// Typing a product means "track it", so the new watch starts right away.
		m, err := fleet.Owned(view.ID, account.ID)
		if err == nil {
			cfg.Monitor.Enabled = true
			view, err = m.Update(cfg, view.Revision)
		}
		if err != nil {
			settingsError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(201)
		writeJSON(w, view)
	})
}
