package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/products"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

// forget-seller only says what it would delete, until it gets -yes.
func TestForgetSellerIsADryRunWithoutYes(t *testing.T) {
	ctx := t.Context()
	st, err := store.OpenStore(ctx, testkit.Postgres(t), testkit.Mongo(t), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.Mongo.UpsertSellers(ctx, now, []products.SeenSeller{{ID: 5, Name: "Piet"}}); err != nil {
		t.Fatal(err)
	}
	run := func(arg string, yes bool) string {
		t.Helper()
		var out bytes.Buffer
		if err := runSellerData(ctx, &out, st, "forget-seller", []string{arg}, yes, now); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	skipped := func() int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM skipped_sellers`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	out := run("https://www.marktplaats.nl/u/piet/5/", false)
	if !strings.Contains(out, "Dry run, nothing changed. Seller 5 (stored as \"Piet\")") || !strings.Contains(out, "Their profile is deleted too.") ||
		!strings.Contains(out, "run it again with -yes") || strings.Contains(out, "no name") || skipped() != 0 {
		t.Fatalf("dry run: %q", out)
	}
	if name, err := st.Mongo.SellerName(ctx, 5); err != nil || name != "Piet" {
		t.Fatalf("the dry run deleted the seller: %q %v", name, err)
	}
	// A bare number we have nothing about: say so, so it gets checked.
	if out := run("6", false); !strings.Contains(out, "We have no name for this seller ID") || skipped() != 0 {
		t.Fatalf("unknown seller: %q", out)
	}

	out = run("https://www.marktplaats.nl/u/piet/5/", true)
	if !strings.Contains(out, "Seller 5 (stored as \"Piet\") is forgotten") || !strings.Contains(out, "took them out of") || skipped() != 1 {
		t.Fatalf("with -yes: %q", out)
	}
	if name, err := st.Mongo.SellerName(ctx, 5); err != nil || name != "" {
		t.Fatalf("the seller is still there: %q %v", name, err)
	}
	if out := run("5", false); !strings.Contains(out, "on the skip list already") {
		t.Fatalf("again: %q", out)
	}

	var pruned bytes.Buffer
	if err := runSellerData(ctx, &pruned, st, "prune-listings", nil, false, now); err != nil || !strings.Contains(pruned.String(), "not seen for 90 days") {
		t.Fatalf("prune-listings: %q %v", pruned.String(), err)
	}
}
