package marktplaats

import (
	"fmt"
	"testing"
)

// The regex cache stops growing at its cap, and patterns past it still work
// and are cached again (#115).
func TestCachedRegexpStopsGrowing(t *testing.T) {
	for i := range regexpCacheMax + 50 {
		if !CachedRegexp(fmt.Sprintf(`\bword%d\b`, i)).MatchString(fmt.Sprintf("a word%d b", i)) {
			t.Fatalf("pattern %d doesn't match", i)
		}
	}
	dealRegex.RLock()
	n := len(dealRegex.m)
	dealRegex.RUnlock()
	if n > regexpCacheMax {
		t.Fatalf("%d patterns cached, want at most %d", n, regexpCacheMax)
	}
	again := CachedRegexp(`a fixed pattern`)
	if CachedRegexp(`a fixed pattern`) != again {
		t.Fatal("a pattern used after the cap is not cached again")
	}
}
