package config

import (
	"errors"
	"slices"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

func TestDecodeDealRules(t *testing.T) {
	r, err := DecodeDealRules([]byte(`{"good_deal_percent": 20, "damage": [" Kapot ", "kapot", "werkt  niet"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.GoodDealPercent != 20 || r.MinComparables != 5 || !slices.Equal(r.Damage, []string{"kapot", "werkt niet"}) || len(r.Wanted) == 0 {
		t.Fatalf("decoded: %+v", r)
	}
	for _, body := range []string{
		`{"compare": "everything"}`, `{"good_deal_percent": 0}`, `{"too_good_percent": 90}`, `{"min_comparables": 1}`,
		`{"damage": ["<script>"]}`, `{"unknown": 1}`, `{"fresh_minutes": 1}`, `{"chance_offer_percent": 40, "chance_floor_percent": 70}`, `[]`,
	} {
		if _, err := DecodeDealRules([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		} else if _, ok := errors.AsType[*i18n.Error](err); !ok {
			t.Errorf("%s: %v has no text for the page", body, err)
		}
	}
	if (Config{}).DealRules().MinComparables != 5 || DefaultDealRules().Validate() != nil {
		t.Fatal("no rules should be the defaults")
	}
}
