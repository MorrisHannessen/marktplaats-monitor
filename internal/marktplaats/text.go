package marktplaats

import (
	"html"
	"regexp"
	"strings"
	"sync"
)

// dealRegex is the cache; reads take the read lock, a new pattern the write
// lock, so its size never passes regexpCacheMax.
var dealRegex = struct {
	sync.RWMutex
	m map[string]*regexp.Regexp
}{m: map[string]*regexp.Regexp{}}

// regexpCacheMax caps the cache. Some patterns are made from the words of a
// search, so without a cap every new search would stay in memory (#115).
// When it is full the cache starts again empty: the patterns in use come back
// at their next use.
const regexpCacheMax = 2000

// CachedRegexp compiles pattern once and keeps it, up to regexpCacheMax patterns.
func CachedRegexp(pattern string) *regexp.Regexp {
	dealRegex.RLock()
	r, ok := dealRegex.m[pattern]
	dealRegex.RUnlock()
	if ok {
		return r
	}
	compiled := regexp.MustCompile(pattern)
	dealRegex.Lock()
	defer dealRegex.Unlock()
	if r, ok := dealRegex.m[pattern]; ok {
		return r
	}
	if len(dealRegex.m) >= regexpCacheMax {
		clear(dealRegex.m)
	}
	dealRegex.m[pattern] = compiled
	return compiled
}
func HasPattern(text, pattern string) bool { return CachedRegexp(pattern).MatchString(text) }
func ListingText(text string) string {
	text = html.UnescapeString(CachedRegexp(`<[^>]*>`).ReplaceAllString(text, " "))
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
