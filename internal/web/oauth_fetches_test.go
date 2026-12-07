package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"marktplaats-monitor/internal/clientfetch"
)

func TestClientFetchLimits(t *testing.T) {
	now := time.Now()
	at := func(c *clientFetches, when time.Time) *clientFetches {
		c.now = func() time.Time { return when }
		return c
	}
	allowed := func(c *clientFetches, account, url string) bool {
		_, _, ok := c.allow(account, url)
		return ok
	}
	c := at(newClientFetches(), now)
	for i := range clientFetchesPerAccount {
		if !allowed(c, "a", fmt.Sprintf("https://x.example/%d", i)) {
			t.Fatalf("fetch %d of an account refused", i)
		}
	}
	if allowed(c, "a", "https://x.example/one-more") {
		t.Fatal("a fetch past the account's limit allowed")
	}
	if !allowed(at(c, now.Add(clientFetchWindow+time.Second)), "a", "https://x.example/one-more") {
		t.Fatal("a fetch after the window refused")
	}
	// Everyone together.
	c = at(newClientFetches(), now)
	for i := range clientFetchesTotal {
		if !allowed(c, fmt.Sprintf("account-%d", i), "https://x.example/doc") {
			t.Fatalf("fetch %d refused", i)
		}
	}
	if allowed(c, "someone-else", "https://x.example/doc") {
		t.Fatal("a fetch past the total allowed")
	}
	// A failed URL waits.
	c = at(newClientFetches(), now)
	c.fail("https://x.example/bad")
	if allowed(at(c, now.Add(time.Minute)), "a", "https://x.example/bad") {
		t.Fatal("a URL that just failed is fetched again")
	}
	if !allowed(at(c, now.Add(clientFetchFailedFor+time.Second)), "a", "https://x.example/bad") {
		t.Fatal("a URL that failed long ago is refused")
	}
}

// The server can't be made to fetch without limit (#104): a failed document
// isn't fetched again at once, and an account past its limit gets
// errOAuthBusy without a fetch. Only a local test server is fetched.
func TestClientDocumentFetchesAreLimited(t *testing.T) {
	st := testStore(t)
	var hits atomic.Int64
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(tls.Close)
	o := newOAuthServer(st, front{})
	o.http = tls.Client()
	o.anyPort = true
	o.http.CheckRedirect = publicHTTPClient().CheckRedirect

	failing := tls.URL + "/missing.json"
	for range 3 {
		if _, err := o.client(t.Context(), failing, "account-a"); !errors.Is(err, errOAuthClient) && !errors.Is(err, errOAuthBusy) {
			t.Fatalf("failing document: %v", err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("a failing document was fetched %d times, want 1", n)
	}
	for i := range 2 * clientFetchesPerAccount {
		_, _ = o.client(t.Context(), fmt.Sprintf("%s/doc.json?n=%d", tls.URL, i), "account-b")
	}
	if n := hits.Load(); n != 1+clientFetchesPerAccount {
		t.Fatalf("one account made %d fetches, want %d", n-1, clientFetchesPerAccount)
	}
	if _, err := o.client(t.Context(), tls.URL+"/doc.json?n=last", "account-b"); !errors.Is(err, errOAuthBusy) {
		t.Fatalf("past the limit: %v, want errOAuthBusy", err)
	}
}

// The authorize page answers 429 past the limit.
func TestAuthorizePageAnswersBusy(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://localhost/api/oauth/authorize", nil)
	authorizeFailed(w, r, errOAuthBusy)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "oauth.client_busy") {
		t.Fatalf("busy: %d %s", w.Code, w.Body)
	}
}

// The real fetcher only dials port 443, and never keeps a connection. Only the
// check is called here: nothing is dialled.
func TestPublicHTTPClientOnlyPort443(t *testing.T) {
	c := publicHTTPClient()
	if tr, ok := c.Transport.(*http.Transport); !ok || !tr.DisableKeepAlives {
		t.Fatal("keep-alives are on")
	}
	for address, want := range map[string]string{
		"8.8.8.8:443":       "",
		"8.8.8.8:8443":      "only port 443",
		"[2606:4700::1]:80": "only port 443",
		"10.0.0.1:443":      "not a public address",
	} {
		err := dialAllowed(address)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", address, err, want)
		}
	}
}

// Every scheme in AppSchemes is allowed; it is the one list to change.
func TestAppSchemesAreAllowed(t *testing.T) {
	if len(AppSchemes) == 0 {
		t.Fatal("no app schemes")
	}
	for scheme := range AppSchemes {
		if !redirectURIAllowed(scheme + "://app.example/callback") {
			t.Errorf("%s is in AppSchemes but refused", scheme)
		}
	}
}

// Only https, loopback, a scheme with a dot or one in AppSchemes: one that
// starts a program of the system is refused, and app names lose what could
// turn the consent page's text around (#112).
func TestRedirectSchemesAndClientNames(t *testing.T) {
	for uri, ok := range map[string]bool{
		"cursor://anysphere.cursor-retrieval/oauth": true, "vscode://vscode.github/callback": true,
		"ms-msdt://id/PCWDiagnostic": false, "search-ms://query=x": false, "ms-officecmd:/x": false,
		"chrome-extension://abc/cb": false, "jnlp://evil.example/app.jnlp": false, "steam://run/1": false,
		"mhtml://evil.example/x": false, "smb://host/share": false, "webcal://evil.example/x": false,
		"zoommtg://zoom.us/join": false, "msteams:/l/x": false, "windowsdefender://threat": false,
		"com.example.app:/oauth/cb": true, "com.google.chrome:/x": false, "windsurf://codeium.windsurf/cb": true,
		"claude://claude.ai/cb": true, "vscode-insiders://vscode.github/cb": true,
	} {
		if got := redirectURIAllowed(uri); got != ok {
			t.Errorf("%s: %v, want %v", uri, got, ok)
		}
	}
	for name, want := range map[string]string{
		"Claude":                     "Claude",
		"Evil\u202e(moc.edualc)":     "Evilmoc.edualc",
		"Claude (claude.ai)":         "Claude claude.ai",
		"Claude · https://claude.ai": "Claude httpsclaude.ai",
		"me@claude.ai | Claude":      "meclaude.ai Claude",
		"  two\tspaces\n":            "two spaces",
		"":                           "fallback.example",
		strings.Repeat("a", 80):      strings.Repeat("a", 60),
		"zero\u200bwidth\u0007bell":  "zerowidthbell",
	} {
		if got := clientName(name, "fallback.example"); got != want {
			t.Errorf("clientName(%q) = %q, want %q", name, got, want)
		}
	}
	// A name that cleans to nothing is the fallback too.
	if got := clientName("()"+string(rune(0x202e)), "fallback.example"); got != "fallback.example" {
		t.Errorf("a name of brackets: %q", got)
	}
	// The fallback, the client_id, is cleaned too.
	if got := clientName("", "https://evil.example/"+string(rune(0x202e))+"(moc.edualc)"); got != "https://evil.example/moc.edualc" {
		t.Errorf("fallback: %q", got)
	}
}

// Past the limit, a stored document that is due to be read again still works:
// only clients we don't know yet wait (#104). A URL that can't be fetched
// doesn't count toward the limit.
func TestClientFetchLimitKeepsStoredClients(t *testing.T) {
	st := testStore(t)
	o := newOAuthServer(st, front{})
	o.http = &http.Client{Transport: http.NewFileTransport(http.Dir(t.TempDir()))} // never used
	for range 2 * clientFetchesPerAccount {
		if _, err := o.client(t.Context(), "https://no-path.example", "account-c"); !errors.Is(err, errOAuthClient) {
			t.Fatalf("a URL without a path: %v", err)
		}
	}
	if _, _, ok := o.fetches.allow("account-c", "https://doc.example/check"); !ok {
		t.Fatal("URLs that can't be fetched counted toward the limit")
	}
	for i := range clientFetchesPerAccount {
		o.fetches.allow("account-c", fmt.Sprintf("https://doc.example/%d", i))
	}
	stale := "https://claude.example/oauth/metadata.json"
	execSQL(t, st, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at, fetched_at)
		VALUES ($1, 'metadata', 'Claude', ARRAY[$2], now() - interval '3 days', now() - interval '2 days')`, stale, claudeCallback)
	client, err := o.client(t.Context(), stale, "account-c")
	if err != nil || client.Name != "Claude" {
		t.Fatalf("a stored client past the limit: %+v %v", client, err)
	}
}

// A URL with another port than 443 is refused before it counts, and a request
// that went away doesn't mark the URL failed (#104).
func TestClientFetchPortAndCancel(t *testing.T) {
	st := testStore(t)
	o := newOAuthServer(st, front{})
	for range 2 * clientFetchesPerAccount {
		if _, err := o.client(t.Context(), "https://doc.example:8443/client.json", "account-d"); !errors.Is(err, errOAuthClient) {
			t.Fatalf("port 8443: %v", err)
		}
	}
	if _, _, ok := o.fetches.allow("account-d", "https://doc.example/check"); !ok {
		t.Fatal("URLs with another port counted toward the limit")
	}
	var hits atomic.Int64
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first answer comes late: the request has gone by then.
		if hits.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(tls.Close)
	o.http, o.anyPort = tls.Client(), true
	id := tls.URL + "/client.json"
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, _ = o.client(ctx, id, "account-e")
	if _, err := o.client(t.Context(), id, "account-e"); !errors.Is(err, errOAuthClient) {
		t.Fatalf("after a cancelled request: %v, want errOAuthClient from a new fetch", err)
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("the document was fetched %d times, want 2: a cancelled request marked it failed", n)
	}
}

// A refusal says how long until the fetch would be allowed, for each limit
// and for limits that overlap: the longest wait, with every limit it hit
// (#121).
func TestClientFetchWaits(t *testing.T) {
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	clock := start
	c := newClientFetches()
	c.now = func() time.Time { return clock }
	refused := func(account, url string, wait time.Duration, reasons ...string) {
		t.Helper()
		got, why, ok := c.allow(account, url)
		if ok || got != wait || !slices.Equal(why, reasons) {
			t.Fatalf("%s %s: %v %v %v, want %v %v", account, url, got, why, ok, wait, reasons)
		}
	}

	// The account limit: free when its first fetch leaves the hour.
	for i := range clientFetchesPerAccount {
		clock = start.Add(time.Duration(i) * time.Minute)
		if _, _, ok := c.allow("a", fmt.Sprintf("https://doc.example/a%d", i)); !ok {
			t.Fatalf("fetch %d refused", i)
		}
	}
	clock = start.Add(20 * time.Minute)
	refused("a", "https://doc.example/a-more", 40*time.Minute, clientfetch.Account)

	// A failed URL: 10 minutes from the failure.
	c.fail("https://doc.example/bad")
	clock = clock.Add(3 * time.Minute)
	refused("b", "https://doc.example/bad", 7*time.Minute, clientfetch.Failed)
	// The same URL for the full account: the longer wait.
	refused("a", "https://doc.example/bad", 37*time.Minute, clientfetch.Failed, clientfetch.Account)

	// The total: free when the oldest of all fetches leaves the hour.
	for i := clientFetchesPerAccount; i < clientFetchesTotal; i++ {
		if _, _, ok := c.allow(fmt.Sprintf("u%d", i), fmt.Sprintf("https://doc.example/t%d", i)); !ok {
			t.Fatalf("fetch %d refused", i)
		}
	}
	refused("z", "https://doc.example/z", 37*time.Minute, clientfetch.Total)
	refused("a", "https://doc.example/z", 37*time.Minute, clientfetch.Account, clientfetch.Total)
	clock = start.Add(time.Hour)
	if _, _, ok := c.allow("z", "https://doc.example/z"); !ok {
		t.Fatal("refused after the first fetch left the hour")
	}
}

// Through the client lookup: an app that has to wait gets the real
// Retry-After and is counted on /metrics; one whose stored copy serves is not
// counted, as it didn't wait (#121).
func TestClientLookupWaitsAndCounts(t *testing.T) {
	st := testStore(t)
	o := newOAuthServer(st, front{})
	o.http = &http.Client{Transport: http.NewFileTransport(http.Dir(t.TempDir()))} // never used
	start := time.Now()
	clock := start
	o.fetches.now = func() time.Time { return clock }
	for i := range clientFetchesPerAccount {
		if _, _, ok := o.fetches.allow("acct", fmt.Sprintf("https://doc.example/%d", i)); !ok {
			t.Fatalf("fetch %d refused", i)
		}
	}
	clock = start.Add(20 * time.Minute)
	before := refusedCount(t, clientfetch.Account)
	_, err := o.client(t.Context(), "https://new.example/client.json", "acct")
	if !errors.Is(err, errOAuthBusy) || retryAfter(err) != "2400" {
		t.Fatalf("a new app past the limit: %v, Retry-After %s, want 2400", err, retryAfter(err))
	}
	if got := refusedCount(t, clientfetch.Account) - before; got != 1 {
		t.Fatalf("an app that waited counted %d times, want 1", got)
	}
	stale := "https://claude.example/oauth/metadata.json"
	execSQL(t, st, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at, fetched_at)
		VALUES ($1, 'metadata', 'Claude', ARRAY[$2], now() - interval '3 days', now() - interval '2 days')`, stale, claudeCallback)
	if client, err := o.client(t.Context(), stale, "acct"); err != nil || client.Name != "Claude" {
		t.Fatalf("a stored client past the limit: %+v %v", client, err)
	}
	if got := refusedCount(t, clientfetch.Account) - before; got != 1 {
		t.Fatalf("a stored client that didn't wait was counted: %d", got)
	}
}

func refusedCount(t *testing.T, reason string) int64 {
	t.Helper()
	prefix := fmt.Sprintf("mm_oauth_client_fetches_refused_total{reason=%q} ", reason)
	for line := range strings.Lines(clientfetch.FormatMetrics()) {
		line = strings.TrimSuffix(line, "\n")
		if n, ok := strings.CutPrefix(line, prefix); ok {
			v, err := strconv.ParseInt(n, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatalf("no %s in the metrics", prefix)
	return 0
}

// Retry-After is the wait in whole seconds, rounded up, and the error keeps
// errOAuthBusy's code.
func TestAuthorizePageRetryAfter(t *testing.T) {
	for wait, want := range map[time.Duration]string{40 * time.Minute: "2400", 1500 * time.Millisecond: "2", time.Millisecond: "1", 0: "3600"} {
		w := httptest.NewRecorder()
		authorizeFailed(w, httptest.NewRequest("GET", "http://localhost/api/oauth/authorize", nil), busyError{wait})
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != want || !strings.Contains(w.Body.String(), "oauth.client_busy") {
			t.Errorf("wait %v: %d Retry-After %q %s, want %s", wait, w.Code, w.Header().Get("Retry-After"), w.Body, want)
		}
	}
}
