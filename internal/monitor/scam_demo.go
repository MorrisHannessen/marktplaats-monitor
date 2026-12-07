package monitor

import (
	"context"
	"errors"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/scam"
)

// ScamTestAlert runs the AI check on a made-up suspicious listing and returns the
// result in the alert format, in lang, to show the scam risk.
func ScamTestAlert(ctx context.Context, judge scam.ScamJudge, lang i18n.Lang) string {
	price := int64(32500)
	lat, lon := 51.2775, 3.4436 // Aardenburg, Zeeuws-Vlaanderen
	p := marktplaats.Product{
		ID: "test", Title: "Apple Mac mini M4 16GB 256GB - nieuw in doos", PriceCents: &price, PriceType: "FIXED",
		Description: "Nieuwe Mac mini M4, nooit gebruikt, nog geseald. Ik woon tijdelijk in het buitenland voor werk dus alleen verzenden via PostNL. " +
			"Betalen via Tikkie vooraf, dan verstuur ik hem dezelfde dag. Snel reageren, er is veel interesse. WhatsApp: +44 7700 900123",
		City: "Aardenburg", Delivery: "Verzenden", Latitude: &lat, Longitude: &lon,
		Seller: marktplaats.Seller{ID: 1, Name: "Mark"}, URL: "https://www.marktplaats.nl/",
	}
	median := int64(65000) // what similar ads ask
	risk := scam.AssessScam(p, nil, nil, nil, &median, lang)
	facts := []string{i18n.T(lang, "alert.test.made_up")}
	if judge == nil {
		facts = append(facts, i18n.T(lang, "alert.test.no_ai"))
		return notify.AlertHTML(lang, "mac mini m4", i18n.T(lang, "alert.test.label"), p, &median, facts, risk)
	}
	// The AI reads the rules' reasons in English.
	rules := scam.AssessScam(p, nil, nil, nil, &median, i18n.EN)
	check, err := judge.JudgeScam(ctx, scam.BuildScamCase(p, nil, nil, rules, &median, nil, nil))
	switch {
	case err == nil:
		risk = scam.AssessScam(p, nil, nil, &check, &median, lang)
	case errors.Is(err, ai.ErrNoKey):
		facts = append(facts, i18n.T(lang, "alert.test.no_ai"))
	case errors.Is(err, ai.ErrKeyUnreadable):
		facts = append(facts, i18n.T(lang, "alert.test.key_unreadable"))
	case errors.Is(err, context.DeadlineExceeded):
		facts = append(facts, i18n.T(lang, "alert.test.ai_slow"))
	default:
		// In the alert's language; OpenAI's own message is never in err.
		text, _ := i18n.Message(lang, err)
		facts = append(facts, i18n.T(lang, "alert.test.ai_failed", text))
	}
	return notify.AlertHTML(lang, "mac mini m4", i18n.T(lang, "alert.test.label"), p, &median, facts, risk)
}
