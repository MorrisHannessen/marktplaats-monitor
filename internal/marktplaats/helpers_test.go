package marktplaats

func ptr[T any](value T) *T { return &value }
func sample(id string, price int64) Product {
	return Product{ID: id, Title: "PS5 disc console", Description: "Working console", URL: "https://www.marktplaats.nl/v/games/" + id, PriceCents: ptr(price), PriceType: "FIXED", City: "Utrecht", CategoryID: 2954}
}

func dealProduct(id string, price int64) Product {
	p := sample(id, price)
	p.Title = "PS5 Slim Disc 1TB"
	return p
}
