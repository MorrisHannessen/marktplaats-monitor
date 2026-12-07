package scam

import "marktplaats-monitor/internal/marktplaats"

func ptr[T any](value T) *T { return &value }
func sample(id string, price int64) marktplaats.Product {
	return marktplaats.Product{ID: id, Title: "PS5 disc console", Description: "Working console", URL: "https://www.marktplaats.nl/v/games/" + id, PriceCents: ptr(price), PriceType: "FIXED", City: "Utrecht", CategoryID: 2954}
}

func dealProduct(id string, price int64) marktplaats.Product {
	p := sample(id, price)
	p.Title = "PS5 Slim Disc 1TB"
	return p
}

func scamProduct(description string) marktplaats.Product {
	p := dealProduct("m1", 30000)
	p.Description = description
	p.Seller = marktplaats.Seller{ID: 7, Name: "Jan"}
	p.Delivery = "Ophalen of Verzenden"
	return p
}
