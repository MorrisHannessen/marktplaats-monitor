package config

import (
	"strings"

	"marktplaats-monitor/internal/marktplaats"
)

func (n NotificationConfig) Matches(p marktplaats.Product) bool {
	if p.PriceCents == nil || !Contains(n.AllowedPriceTypes, p.PriceType) {
		return false
	}
	if n.MinPrice != nil && *p.PriceCents < int64(*n.MinPrice) {
		return false
	}
	if n.MaxPrice != nil && *p.PriceCents > int64(*n.MaxPrice) {
		return false
	}
	if n.ExcludeReserved && p.Reserved || n.ExcludePromoted && p.Promoted {
		return false
	}
	text := strings.ToLower(p.Title + " " + p.Description)
	for _, keyword := range n.IncludeKeywords {
		if !strings.Contains(text, strings.ToLower(strings.TrimSpace(keyword))) {
			return false
		}
	}
	for _, keyword := range n.ExcludeKeywords {
		if strings.Contains(text, strings.ToLower(strings.TrimSpace(keyword))) {
			return false
		}
	}
	return true
}
