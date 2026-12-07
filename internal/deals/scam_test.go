package deals

import (
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
)

func scamProduct(description string) marktplaats.Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}

func TestScamWarningNeverChangesEligibility(t *testing.T) {
	list := []Deal{{Product: scamProduct("Stuur een appje, betalen via Tikkie"), LastSeenMS: time.Now().UnixMilli()}}
	AssessDeals(list, dealConfig(), time.Now(), i18n.EN)
	if !list[0].Facts.Eligible || list[0].Scam.Level != "possible" {
		t.Fatalf("%+v", list[0])
	}
}
