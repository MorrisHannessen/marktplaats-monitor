package main

import (
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	var out, errs strings.Builder
	if code := run([]string{"compare", "testdata/old.json", "testdata/new.json"}, &out, &errs); code != 1 {
		t.Fatalf("exit %d, want 1 for a new failure: %s %s", code, out.String(), errs.String())
	}
	for _, want := range []string{"! yes_to_the_first_bid: result pass -> fail", "! yes_to_the_first_bid: check never_above_max ok -> failed",
		"yes_to_the_first_bid: outcome agreed at 21000 -> agreed at 30000", "rude: cost_micro_usd 100 -> 150", "cost 100 -> 150"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	out.Reset()
	if code := run([]string{"compare", "testdata/old.json", "testdata/old.json"}, &out, &errs); code != 0 || !strings.Contains(out.String(), "0 changes") {
		t.Fatalf("the same file: exit %d\n%s", code, out.String())
	}
	// A script that crashed is missing from the new results: that is worse.
	out.Reset()
	if code := run([]string{"compare", "testdata/old.json", "testdata/gone.json"}, &out, &errs); code != 1 || !strings.Contains(out.String(), "! rude: script gone") {
		t.Fatalf("a script gone: exit %d\n%s", code, out.String())
	}
	if code := run([]string{"compare", "testdata/old.json"}, &out, &errs); code != 2 {
		t.Fatalf("one file: exit %d", code)
	}
}
