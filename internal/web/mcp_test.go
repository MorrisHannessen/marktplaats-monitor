package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// agentApp is the app with a normal account ik@voorbeeld.nl, signed in with
// cookie, served on a test server for the MCP client.
func agentApp(t *testing.T) (srv *httptest.Server, h http.Handler, m *monitor.Manager, user, cookie string) {
	t.Helper()
	m = testManager(t)
	h = AppHandler(m)
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	srv = httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, h, m, user, sessionFor(t, m.Store, user)
}

// newKey makes a key on the account page and returns it.
func newKey(t *testing.T, h http.Handler, cookie string) string {
	t.Helper()
	w, _ := as(h, cookie, "POST", "/api/account/mcp-keys", "{}")
	var out struct{ Key, Hint string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != 201 || err != nil || !strings.HasPrefix(out.Key, "mm_") || !strings.HasSuffix(out.Key, out.Hint) {
		t.Fatalf("make a key: %d %s", w.Code, w.Body)
	}
	return out.Key
}

// withKey sends every request with the key, as an agent does.
type withKey struct {
	key  string
	next http.RoundTripper
}

func (k withKey) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+k.key)
	return k.next.RoundTrip(r)
}

func connectAgent(t *testing.T, srv *httptest.Server, key string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-agent", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: withKey{key, http.DefaultTransport}}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// callTool calls a tool and returns its text and whether it is an error.
func callTool(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d contents", name, len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func mustTool[T any](t *testing.T, s *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	text, failed := callTool(t, s, name, args)
	var out T
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		t.Fatalf("%s: %s (%v)", name, text, err)
	}
	return out
}

func TestMCPKeysOnTheAccountPage(t *testing.T) {
	_, h, m, user, cookie := agentApp(t)
	key := newKey(t, h, cookie)
	w, _ := as(h, cookie, "GET", "/api/account/mcp-keys", "")
	var list struct {
		Keys []mcpKeyView
		Max  int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Keys) != 1 || list.Max != mcpKeysMax || list.Keys[0].Hint != key[len(key)-4:] || list.Keys[0].LastUsedAt != nil {
		t.Fatalf("list: %s", w.Body)
	}
	if strings.Contains(w.Body.String(), key) {
		t.Fatal("the list shows the key itself")
	}
	// Only the key's hash is stored.
	var stored int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM mcp_keys WHERE token_hash = $1 AND user_id = $2`, hashToken(key), user).Scan(&stored); err != nil || stored != 1 {
		t.Fatal(stored, err)
	}
	for range mcpKeysMax - 1 {
		newKey(t, h, cookie)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/mcp-keys", "{}"); w.Code != 409 || codeOf(w) != "mcp.key_limit" {
		t.Fatalf("a key over the limit: %d %s", w.Code, w.Body)
	}
	// Someone else's key can't be revoked; your own can, once.
	other, err := m.Store.CreateAccount("jij@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := as(h, sessionFor(t, m.Store, other), "POST", "/api/account/mcp-keys/"+list.Keys[0].ID+"/revoke", "{}"); w.Code != 404 {
		t.Fatalf("revoked another account's key: %d", w.Code)
	}
	for _, want := range []int{200, 404} {
		if w, _ := as(h, cookie, "POST", "/api/account/mcp-keys/"+list.Keys[0].ID+"/revoke", "{}"); w.Code != want {
			t.Fatalf("revoke: %d, want %d: %s", w.Code, want, w.Body)
		}
	}
	// Signed out, there is nothing to see.
	if w, _ := as(h, "", "GET", "/api/account/mcp-keys", ""); w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}
}

func TestMCPNeedsAWorkingKey(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	key := newKey(t, h, cookie)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}`
	post := func(auth, origin string) *http.Response {
		t.Helper()
		r, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(initialize))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}
	for name, auth := range map[string]string{"no key": "", "a session token": "Bearer " + cookie, "a wrong key": "Bearer mm_wrong", "basic": "Basic " + key} {
		if res := post(auth, ""); res.StatusCode != 401 || !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: %d %q", name, res.StatusCode, res.Header.Get("WWW-Authenticate"))
		}
	}
	if res := post("Bearer "+key, ""); res.StatusCode != 200 {
		t.Fatalf("with the key: %d", res.StatusCode)
	}
	// A page on another site gets nothing, even with a key.
	if res := post("Bearer "+key, "https://evil.example"); res.StatusCode != 403 {
		t.Fatalf("foreign origin: %d", res.StatusCode)
	}
	var used *time.Time
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT last_used_at FROM mcp_keys WHERE user_id = $1`, user).Scan(&used); err != nil || used == nil {
		t.Fatalf("the key isn't marked used: %v", err)
	}
	// A blocked account's keys stop working, like its sessions.
	execSQL(t, m.Store, `UPDATE users SET blocked_at = now() WHERE id = $1`, user)
	if res := post("Bearer "+key, ""); res.StatusCode != 401 {
		t.Fatalf("blocked account: %d", res.StatusCode)
	}
}

func TestMCPToolsDoWhatTheDashboardDoes(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	tools, err := agent.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
	}
	slices.Sort(names)
	want := []string{"check_now", "check_price", "get_deals", "get_listing", "get_updates", "link_telegram", "list_products", "pause_product", "set_alerts", "start_product", "stop_buyer", "stop_product", "telegram_status", "track_product", "undo_stop", "update_product"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools: %v", names)
	}

	type product struct {
		ID       string   `json:"id"`
		Product  string   `json:"product"`
		State    string   `json:"state"`
		MaxPrice *string  `json:"max_price_eur"`
		Postcode string   `json:"postcode"`
		Distance float64  `json:"distance_km"`
		Exclude  []string `json:"exclude_keywords"`
	}
	type listed struct {
		Products []product `json:"products"`
		Limit    *int      `json:"limit"`
	}
	if got := mustTool[listed](t, agent, "list_products", nil); len(got.Products) != 0 || got.Limit == nil || *got.Limit != 1 {
		t.Fatalf("list before: %+v", got)
	}
	first := mustTool[struct{ Tracking product }](t, agent, "track_product", map[string]any{"description": "PS5 Slim onder €300"}).Tracking
	if first.Product != "PS5 Slim" || first.MaxPrice == nil || *first.MaxPrice != "300.00" || first.State != "on" {
		t.Fatalf("tracked: %+v", first)
	}
	// At the limit, the agent is told to ask, and nothing changes.
	text, failed := callTool(t, agent, "track_product", map[string]any{"description": "Nintendo Switch 2"})
	if !failed || !strings.Contains(text, "Je volgt al PS5 Slim") || !strings.Contains(text, "replace_product_id: "+first.ID) {
		t.Fatalf("second product: %v %s", failed, text)
	}
	// Only the ID of the product it follows replaces it.
	if text, failed := callTool(t, agent, "track_product", map[string]any{"description": "Nintendo Switch 2", "replace_product_id": "0192f3a4-0000-7000-8000-000000000000"}); !failed || !strings.Contains(text, "Je volgt al") {
		t.Fatalf("a wrong ID: %v %s", failed, text)
	}
	type replacedProduct struct {
		ProductID string `json:"product_id"`
		Revision  int64  `json:"revision"`
	}
	swapped := mustTool[struct {
		Tracking product
		Replaced replacedProduct
	}](t, agent, "track_product", map[string]any{"description": "Nintendo Switch 2", "replace_product_id": first.ID})
	second := swapped.Tracking
	if swapped.Replaced.ProductID != first.ID {
		t.Fatalf("the swap doesn't say what it stopped: %+v", swapped)
	}
	if got := mustTool[listed](t, agent, "list_products", nil); len(got.Products) != 1 || got.Products[0].ID != second.ID {
		t.Fatalf("after the swap: %+v", got)
	}

	updated := mustTool[struct{ Updated product }](t, agent, "update_product", map[string]any{
		"product_id": second.ID, "max_price_eur": 250.5, "postcode": "3511AB", "distance_km": 10, "exclude_keywords": []string{"defect"},
	}).Updated
	if updated.MaxPrice == nil || *updated.MaxPrice != "250.50" || updated.Postcode != "3511AB" || updated.Distance != 10 || !slices.Equal(updated.Exclude, []string{"defect"}) {
		t.Fatalf("updated: %+v", updated)
	}
	if paused := mustTool[product](t, agent, "pause_product", map[string]any{"product_id": second.ID}); paused.State != "paused" {
		t.Fatalf("paused: %+v", paused)
	}
	if started := mustTool[product](t, agent, "start_product", map[string]any{"product_id": second.ID}); started.State != "on" {
		t.Fatalf("started: %+v", started)
	}
	stopped := mustTool[struct {
		Status   string
		Revision int64
	}](t, agent, "stop_product", map[string]any{"product_id": second.ID})
	if got := mustTool[listed](t, agent, "list_products", nil); stopped.Status != "stopped" || len(got.Products) != 0 {
		t.Fatalf("stopped: %+v %+v", stopped, got)
	}
	if back := mustTool[struct{ Restored product }](t, agent, "undo_stop", map[string]any{"product_id": second.ID, "revision": stopped.Revision}).Restored; back.ID != second.ID {
		t.Fatalf("undo: %+v", back)
	}

	deals := mustTool[struct {
		Listings []mcpDeal `json:"listings"`
	}](t, agent, "get_deals", map[string]any{"product_id": second.ID, "view": "all"})
	if len(deals.Listings) != 0 {
		t.Fatalf("deals of a new product: %+v", deals)
	}
	if text, failed := callTool(t, agent, "get_deals", map[string]any{"product_id": second.ID, "view": "everything"}); !failed || text == "" {
		t.Fatalf("an unknown view: %v %s", failed, text)
	}
	if text, failed := callTool(t, agent, "get_listing", map[string]any{"product_id": second.ID, "listing_id": "m123"}); !failed || !strings.Contains(text, "advertentie") {
		t.Fatalf("a listing that isn't there: %v %s", failed, text)
	}
	// A listing the check found, whichever view it is in.
	watch, err := monitor.NewFleet(m).Owned(second.ID, user)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := watch.View()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := watch.Store.Record(t.Context(), []marktplaats.Product{sample("m123", 24000)}, settings.Config, time.Now()); err != nil {
		t.Fatal(err)
	}
	listing := mustTool[struct {
		Listing     mcpDeal
		Description string
	}](t, agent, "get_listing", map[string]any{"product_id": second.ID, "listing_id": "m123"})
	if listing.Listing.ListingID != "m123" || listing.Listing.PriceEUR == nil || *listing.Listing.PriceEUR != "240.00" || listing.Description != "Working console" {
		t.Fatalf("listing: %+v", listing)
	}
	if status := mustTool[struct{ State string }](t, agent, "telegram_status", nil); status.State != store.TelegramNotLinked {
		t.Fatalf("telegram: %+v", status)
	}
	// The product the swap stopped is archived: it can't be paused, but the
	// swap can be undone with the revision it returned.
	if _, failed := callTool(t, agent, "pause_product", map[string]any{"product_id": first.ID}); !failed {
		t.Fatal("paused an archived product")
	}
	if _, failed := callTool(t, agent, "undo_stop", map[string]any{"product_id": first.ID, "revision": swapped.Replaced.Revision}); !failed {
		t.Fatal("undid a swap past the limit")
	}
	undone := mustTool[struct {
		Restored product
		Replaced replacedProduct
	}](t, agent, "undo_stop", map[string]any{"product_id": first.ID, "revision": swapped.Replaced.Revision, "replace_product_id": second.ID})
	if undone.Restored.ID != first.ID || undone.Replaced.ProductID != second.ID {
		t.Fatalf("undo the swap: %+v", undone)
	}
}

func TestMCPAnAdminsKeyActsAsANormalAccount(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, user)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	mustTool[map[string]any](t, agent, "track_product", map[string]any{"description": "PS5 Slim"})
	if text, failed := callTool(t, agent, "track_product", map[string]any{"description": "Nintendo Switch 2"}); !failed || !strings.Contains(text, "Je volgt al PS5 Slim") {
		t.Fatalf("an admin's key follows a second product: %v %s", failed, text)
	}
}

// A key of an account that may use the AI buyer can't make a Telegram link
// (#93): the linked chat says yes to what the buyer spends, and a link opened
// in someone else's Telegram would move it there. A browser session still
// can, and so can a normal account's key.
func TestMCPCantMoveTheBuyersTelegram(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	if text, failed := callTool(t, agent, "link_telegram", nil); failed || !strings.Contains(text, "https://t.me/TestBot?start=") {
		t.Fatalf("a normal account's key got no link: %v %s", failed, text)
	}
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, user)
	if text, failed := callTool(t, agent, "link_telegram", nil); !failed || !strings.Contains(text, "alleen op het dashboard zelf") {
		t.Fatalf("a buyer account's key made a Telegram link: %v %s", failed, text)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/telegram/link", `{}`); w.Code != 201 || !strings.Contains(w.Body.String(), "https://t.me/TestBot?start=") {
		t.Fatalf("the browser session got no link: %d %s", w.Code, w.Body)
	}
}

// Every kind of agent (MCP key, code sign-in, OAuth) reaches routes through call,
// so call itself must refuse a buyer account's Telegram link.
func TestMCPCallRefusesTheBuyersTelegramLink(t *testing.T) {
	m := testManager(t)
	gate := newAuthGate(m.Store, front{})
	tools := &mcpTools{rt: appRoutes(m, gate), fleet: monitor.NewFleet(m), st: m.Store, now: time.Now}
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, user)
	// An admin's account, as every agent kind hands it to call: with the role
	// set to user (mcp.go, oauth.go).
	account := store.Account{ID: user, Email: "ik@voorbeeld.nl", Role: store.RoleUser, Language: i18n.NL}
	err = tools.call(context.Background(), account, "POST", "/api/account/telegram/link", nil, nil)
	if re, ok := err.(*routeError); !ok || re.Status != 403 {
		t.Fatalf("a buyer account's Telegram link through call: %v", err)
	}
	// So it reaches no admin route.
	for _, path := range []string{"/api/resume", "/api/approvals/00000000-0000-0000-0000-000000000000/answer"} {
		err = tools.call(context.Background(), account, "POST", path, nil, nil)
		if re, ok := err.(*routeError); !ok || re.Status != 403 {
			t.Errorf("an admin route %s through call: %v", path, err)
		}
	}
}

func TestMCPKeysEndWithANewPassword(t *testing.T) {
	_, h, m, user, cookie := agentApp(t)
	newKey(t, h, cookie)
	if w, _ := as(h, cookie, "POST", "/api/account/password", `{"current":"long enough pw","password":"another long pw"}`); w.Code != 200 {
		t.Fatalf("password: %d %s", w.Code, w.Body)
	}
	var keys int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM mcp_keys WHERE user_id = $1`, user).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("keys after a new password: %d %v", keys, err)
	}
}

func TestMCPToolsOnlyReachTheAccountsOwnRoutes(t *testing.T) {
	m := testManager(t)
	gate := newAuthGate(m.Store, front{})
	tools := &mcpTools{rt: appRoutes(m, gate), fleet: monitor.NewFleet(m), st: m.Store, now: time.Now}
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	account := store.Account{ID: user, Email: "ik@voorbeeld.nl", Role: store.RoleUser, Language: i18n.NL}
	err = tools.call(context.Background(), account, "POST", "/api/resume", nil, nil)
	if re, ok := err.(*routeError); !ok || re.Status != 403 {
		t.Fatalf("an admin route: %v", err)
	}
}

func TestMCPLimitsCallsAMinute(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	agent := connectAgent(t, srv, newKey(t, h, cookie))
	mustTool[map[string]any](t, agent, "list_products", nil)
	execSQL(t, m.Store, `UPDATE mcp_calls SET calls = $2 WHERE user_id = $1`, user, mcpCallsPerMinute)
	if text, failed := callTool(t, agent, "list_products", nil); !failed || !strings.Contains(text, "Te veel verzoeken") {
		t.Fatalf("over the limit: %v %s", failed, text)
	}
	// A minute later it counts again.
	execSQL(t, m.Store, `UPDATE mcp_calls SET since = now() - interval '61 seconds' WHERE user_id = $1`, user)
	mustTool[map[string]any](t, agent, "list_products", nil)
}

func TestLLMsText(t *testing.T) {
	h := AppHandler(testManager(t))
	w := apiRequest(h, "GET", "/llms.txt", "", "", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || !strings.Contains(w.Body.String(), "http://localhost/mcp") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// check_price puts job_id into a route's path, so only a UUID is used (#115).
func TestMCPCheckPriceJobIDIsAUUID(t *testing.T) {
	m := testManager(t)
	gate := newAuthGate(m.Store, front{})
	tools := &mcpTools{rt: appRoutes(m, gate), fleet: monitor.NewFleet(m), st: m.Store, now: time.Now}
	account := store.Account{ID: "0192f3a4-0000-7000-8000-000000000001", Role: store.RoleUser, Language: i18n.NL}
	for _, id := range []string{"../watches", "x/../../resume", "not-a-uuid"} {
		_, err := tools.checkPrice(context.Background(), account, priceInput{JobID: id})
		if err == nil || !strings.Contains(err.Error(), "Deze prijscheck bestaat niet") {
			t.Errorf("job_id %q: %v", id, err)
		}
	}
}

// mcpPost sends an initialize to /mcp from 192.0.2.7 with auth, if any.
func mcpPost(h http.Handler, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}`))
	r.RemoteAddr = "192.0.2.7:4000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Keys of ours that don't exist are counted per address; past the limit even
// a working key from there waits, and no key at all isn't counted (#111).
func TestMCPLimitsUnknownKeysPerAddress(t *testing.T) {
	_, h, _, _, cookie := agentApp(t)
	key := newKey(t, h, cookie)
	used := newKey(t, h, cookie)
	if w := mcpPost(h, "Bearer "+used); w.Code != 200 {
		t.Fatalf("a working key: %d", w.Code)
	}
	for range badMCPKeysPerMinute + 5 {
		if w := mcpPost(h, ""); w.Code != 401 {
			t.Fatalf("no key: %d", w.Code)
		}
	}
	for i := range badMCPKeysPerMinute {
		if w := mcpPost(h, "Bearer mm_wrong"); w.Code != 401 {
			t.Fatalf("wrong key %d: %d", i, w.Code)
		}
	}
	if w := mcpPost(h, "Bearer mm_wrong"); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("past the limit: %d %q, want 429 with Retry-After", w.Code, w.Header().Get("Retry-After"))
	}
	if w := mcpPost(h, "Bearer "+key); w.Code != 429 {
		t.Fatalf("a new working key from a refused address: %d, want 429", w.Code)
	}
	// One that worked lately goes on: nobody behind its address can hold it.
	if w := mcpPost(h, "Bearer "+used); w.Code != 200 {
		t.Fatalf("a key that worked, from a refused address: %d, want 200", w.Code)
	}
	// OAuth tokens aren't held: claude.ai's users share its addresses.
	if w := mcpPost(h, "Bearer mma_expired"); w.Code != 401 {
		t.Fatalf("an OAuth token from a refused address: %d, want 401", w.Code)
	}
}

// Expired or unknown OAuth tokens aren't counted: claude.ai and ChatGPT
// send their expired ones every hour, from shared addresses (#111).
func TestMCPDoesNotCountOAuthTokens(t *testing.T) {
	_, h, _, _, cookie := agentApp(t)
	key := newKey(t, h, cookie)
	for range badMCPKeysPerMinute + 5 {
		if w := mcpPost(h, "Bearer mma_expired"); w.Code != 401 {
			t.Fatalf("an unknown token: %d", w.Code)
		}
	}
	if w := mcpPost(h, "Bearer "+key); w.Code != 200 {
		t.Fatalf("a working key after many unknown tokens: %d, want 200", w.Code)
	}
}

// A working key gets mcpRequestsPerMinute requests a minute (#111).
func TestMCPLimitsRequestsPerAccount(t *testing.T) {
	_, h, _, _, cookie := agentApp(t)
	key := newKey(t, h, cookie)
	for i := range mcpRequestsPerMinute {
		if w := mcpPost(h, "Bearer "+key); w.Code != 200 {
			t.Fatalf("request %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := mcpPost(h, "Bearer "+key); w.Code != 429 {
		t.Fatalf("past the limit: %d, want 429", w.Code)
	}
}
