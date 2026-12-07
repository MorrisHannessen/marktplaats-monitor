package main

import (
	"testing"
	"time"

	"marktplaats-monitor/internal/products"
)

func TestSearchRetention(t *testing.T) {
	day := 24 * time.Hour
	for _, tt := range []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{value: "", want: products.DefaultSearchRetention},
		{value: "7", want: 7 * day},
		{value: "3650", want: 3650 * day},
		{value: "0", wantErr: true},
		{value: "-1", wantErr: true},
		{value: "3651", wantErr: true},
		{value: "30d", wantErr: true},
		{value: "1.5", wantErr: true},
	} {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("SEARCH_RETENTION_DAYS", tt.value)
			got, err := searchRetention()
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("searchRetention() = %v, %v; want %v, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
