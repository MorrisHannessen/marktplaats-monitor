package products

import (
	"bytes"
	"math"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestInsertSearchRequiresFetchedAt(t *testing.T) {
	if _, err := (&Store{}).InsertSearch(t.Context(), Search{WatchID: "default"}); err == nil {
		t.Fatal("InsertSearch() error = nil, want an error without FetchedAt")
	}
}

func TestInsertSearchNeedsOneOwner(t *testing.T) {
	now := time.Now()
	for _, search := range []Search{
		{FetchedAt: now},
		{WatchID: "0192f3a4-0000-7000-8000-000000000001", JobID: "0192f3a4-0000-7000-8000-000000000002", FetchedAt: now},
	} {
		if _, err := (&Store{}).InsertSearch(t.Context(), search); err == nil {
			t.Errorf("InsertSearch(watch %q, job %q) error = nil, want exactly one of them required", search.WatchID, search.JobID)
		}
	}
}

func TestFindSearchesChecksArguments(t *testing.T) {
	if _, err := (&Store{}).FindSearches(t.Context(), "0192f3a4-0000-7000-8000-000000000001", 0); err == nil {
		t.Error("FindSearches() error = nil, want an error for limit 0")
	}
	if _, err := (&Store{}).FindSearches(t.Context(), "", 1); err == nil {
		t.Error("FindSearches() error = nil, want an error without a watch ID")
	}
}

func TestRawFromJSON(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		wantErr bool
		want    bson.D
	}{
		{
			name: "types and key order",
			json: ` {"itemId":"m123","priceCents":4500,"big":9007199254740993,"latitude":52.37,"reserved":false,"seller":null,"imageUrls":["a","b"],"title":"$100 deal"} `,
			want: bson.D{
				{Key: "itemId", Value: "m123"},
				{Key: "priceCents", Value: int32(4500)},
				{Key: "big", Value: int64(9007199254740993)},
				{Key: "latitude", Value: 52.37},
				{Key: "reserved", Value: false},
				{Key: "seller", Value: nil},
				{Key: "imageUrls", Value: bson.A{"a", "b"}},
				{Key: "title", Value: "$100 deal"},
			},
		},
		{
			name: "Extended JSON keys stay plain objects",
			json: `{"a":{"$oid":"x"},"b":{"$date":1},"c":{"$numberLong":"5"}}`,
			want: bson.D{
				{Key: "a", Value: bson.D{{Key: "$oid", Value: "x"}}},
				{Key: "b", Value: bson.D{{Key: "$date", Value: int32(1)}}},
				{Key: "c", Value: bson.D{{Key: "$numberLong", Value: "5"}}},
			},
		},
		{
			name: "numbers keep their exact value",
			json: `{"huge":12345678901234567890,"big":1e400,"small":1e-400,"precise":0.12345678901234567890123,"trailing":1.50,"negZero":-0,"tooLong":1234567890123456789012345678901234567890}`,
			want: bson.D{
				{Key: "huge", Value: mustDecimal(t, "12345678901234567890")},
				{Key: "big", Value: mustDecimal(t, "1e400")},
				{Key: "small", Value: mustDecimal(t, "1e-400")},
				{Key: "precise", Value: mustDecimal(t, "0.12345678901234567890123")},
				{Key: "trailing", Value: 1.5},
				{Key: "negZero", Value: math.Copysign(0, -1)},
				{Key: "tooLong", Value: "1234567890123456789012345678901234567890"},
			},
		},
		{name: "array", json: `[{"itemId":"m1"}]`, wantErr: true},
		{name: "invalid", json: `{"itemId":`, wantErr: true},
		{name: "trailing data", json: `{"a":1} {"b":2}`, wantErr: true},
		{name: "empty", json: ``, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw, err := RawFromJSON([]byte(tt.json))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("RawFromJSON() = %v, want an error", raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("RawFromJSON() error = %v", err)
			}
			want, err := bson.Marshal(tt.want)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(want, raw) {
				t.Errorf("RawFromJSON() = %v, want %v", raw, bson.Raw(want))
			}
		})
	}
}

func mustDecimal(t *testing.T, s string) bson.Decimal128 {
	t.Helper()
	d, err := bson.ParseDecimal128(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSameDecimal(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"1.50", "1.5", true},
		{"15E-1", "1.5", true},
		{"0.000", "0", true},
		{"-0.0", "-0", true},
		{"1E+400", "1e400", true},
		{"52.37", "52.37", true},
		{"0.12345678901234567890123", "0.12345678901234568", false},
		{"1", "-1", false},
		{"1e99999999999999999999", "1", false},
		{"abc", "abc", false},
	}
	for _, tt := range tests {
		if got := sameDecimal(tt.a, tt.b); got != tt.want {
			t.Errorf("sameDecimal(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
		}
	}
}
