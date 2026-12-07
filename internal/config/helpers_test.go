package config

import "marktplaats-monitor/internal/marktplaats"

func ptr[T any](value T) *T { return &value }

// Existing tests continue to cover the explicitly supported manual-filter mode.
// Price-first defaults and their additional safeguards have their own tests.
func manualTestConfig() Config {
	c := DefaultConfig()
	c.Search.Discovery = "manual"
	return c
}
func sample(id string, price int64) marktplaats.Product {
	return marktplaats.Product{ID: id, Title: "PS5 disc console", Description: "Working console", URL: "https://www.marktplaats.nl/v/games/" + id, PriceCents: ptr(price), PriceType: "FIXED", City: "Utrecht", CategoryID: 2954}
}
