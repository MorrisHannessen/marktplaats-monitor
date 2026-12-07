package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

const claudeCallback = "https://claude.ai/api/mcp/auth_callback"

// oauthApp is agentApp with APP_URL set to the test server's address, as in
// production: the issuer and /mcp's address then don't depend on the Host.
func oauthApp(t *testing.T) (srv *httptest.Server, h http.Handler, m *monitor.Manager, user, cookie string) {
	t.Helper()
	srv = httptest.NewUnstartedServer(nil)
	t.Setenv("APP_URL", "http://"+srv.Listener.Addr().String())
	m = testManager(t)
	h = AppHandler(m)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(srv.Close)
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	return srv, h, m, user, sessionFor(t, m.Store, user)
}

func pkcePair(seed string) (verifier, challenge string) {
	verifier = strings.Repeat(seed, 43)[:43]
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// call sends a request to the test server and decodes a JSON answer.
func call(t *testing.T, method, address, contentType, body string, header ...string) (*http.Response, map[string]any) {
	t.Helper()
	r, _ := http.NewRequest(method, address, strings.NewReader(body))
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return res, out
}

func registerClient(t *testing.T, srv *httptest.Server, body string) (*http.Response, map[string]any) {
	t.Helper()
	return call(t, "POST", srv.URL+"/oauth/register", "application/json", body)
}

func mustRegister(t *testing.T, srv *httptest.Server, redirect string) string {
	t.Helper()
	res, out := registerClient(t, srv, fmt.Sprintf(`{"client_name":"Claude","redirect_uris":[%q],"grant_types":["authorization_code","refresh_token"]}`, redirect))
	id, _ := out["client_id"].(string)
	if res.StatusCode != 201 || !strings.HasPrefix(id, "mmc_") || out["token_endpoint_auth_method"] != "none" || out["client_secret"] != nil {
		t.Fatalf("register: %d %v", res.StatusCode, out)
	}
	return id
}

func authorizeQuery(client, redirect, challenge string) url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect}, "state": {"st4te"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "scope": {"account"}}
}

// allow is Toestaan on the consent page; it returns where the page goes.
func allow(t *testing.T, h http.Handler, cookie string, q url.Values, yes bool) *url.URL {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": "?" + q.Encode(), "allow": yes})
	w, _ := as(h, cookie, "POST", "/api/oauth/authorize", string(body))
	var out struct{ Redirect string }
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || err != nil || out.Redirect == "" {
		t.Fatalf("authorize: %d %s", w.Code, w.Body)
	}
	u, err := url.Parse(out.Redirect)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func exchange(t *testing.T, srv *httptest.Server, form url.Values) (*http.Response, map[string]any) {
	t.Helper()
	return call(t, "POST", srv.URL+"/oauth/token", "application/x-www-form-urlencoded", form.Encode())
}

// signIn runs the whole flow and returns the access and refresh tokens.
func signIn(t *testing.T, srv *httptest.Server, h http.Handler, cookie, client string) (access, refresh string) {
	t.Helper()
	verifier, challenge := pkcePair("v")
	code := allow(t, h, cookie, authorizeQuery(client, claudeCallback, challenge), true).Query().Get("code")
	res, out := exchange(t, srv, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {client},
		"redirect_uri": {claudeCallback}, "code_verifier": {verifier}, "resource": {srv.URL + "/mcp"}})
	access, _ = out["access_token"].(string)
	refresh, _ = out["refresh_token"].(string)
	if res.StatusCode != 200 || !strings.HasPrefix(access, oauthAccessPrefix) || !strings.HasPrefix(refresh, oauthRefreshPrefix) {
		t.Fatalf("token: %d %v", res.StatusCode, out)
	}
	return access, refresh
}

func mcpStatus(t *testing.T, srv *httptest.Server, token string) int {
	t.Helper()
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}`
	res, _ := call(t, "POST", srv.URL+"/mcp", "application/json", initialize, "Accept", "application/json, text/event-stream", "Authorization", "Bearer "+token)
	return res.StatusCode
}

func TestOAuthMetadataAndTheChallengeOnMCP(t *testing.T) {
	srv, _, _, _, _ := oauthApp(t)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		res, out := call(t, "GET", srv.URL+path, "", "")
		if res.StatusCode != 200 || out["resource"] != srv.URL+"/mcp" || fmt.Sprint(out["authorization_servers"]) != "["+srv.URL+"]" || res.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %d %v", path, res.StatusCode, out)
		}
	}
	res, out := call(t, "GET", srv.URL+"/.well-known/oauth-authorization-server", "", "")
	if res.StatusCode != 200 || out["issuer"] != srv.URL || out["token_endpoint"] != srv.URL+"/oauth/token" || out["authorization_endpoint"] != srv.URL+"/oauth/authorize" ||
		fmt.Sprint(out["code_challenge_methods_supported"]) != "[S256]" || out["client_id_metadata_document_supported"] != true || out["authorization_response_iss_parameter_supported"] != true {
		t.Fatalf("authorization server: %d %v", res.StatusCode, out)
	}
	// A preflight from a browser-based client.
	if res, _ := call(t, "OPTIONS", srv.URL+"/oauth/token", "", "", "Origin", "https://inspector.example", "Access-Control-Request-Method", "POST"); res.StatusCode != 204 {
		t.Fatalf("preflight: %d", res.StatusCode)
	}
	// /mcp without a token says where to sign in (RFC 9728).
	res, _ = call(t, "POST", srv.URL+"/mcp", "application/json", `{}`)
	if want := `resource_metadata="` + srv.URL + `/.well-known/oauth-protected-resource/mcp"`; res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), want) {
		t.Fatalf("challenge: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	// The consent page is an app page, signed in or not.
	if res, _ := call(t, "GET", srv.URL+"/oauth/authorize?client_id=x", "", ""); res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("consent page: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
}

func TestOAuthSignInAndRefresh(t *testing.T) {
	srv, h, m, user, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	verifier, challenge := pkcePair("a")
	q := authorizeQuery(client, claudeCallback, challenge)

	// What the page shows: the app's name and the host it returns to.
	w, _ := as(h, cookie, "GET", "/api/oauth/authorize?"+q.Encode(), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"client_name":"Claude"`) || !strings.Contains(w.Body.String(), `"redirect_host":"claude.ai"`) || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) {
		t.Fatalf("consent: %d %s", w.Code, w.Body)
	}
	back := allow(t, h, cookie, q, true)
	code := back.Query().Get("code")
	if back.Host != "claude.ai" || code == "" || back.Query().Get("state") != "st4te" || back.Query().Get("iss") != srv.URL {
		t.Fatalf("redirect: %s", back)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {client}, "redirect_uri": {claudeCallback}}
	// A wrong verifier gets nothing, and doesn't use the code up.
	form.Set("code_verifier", strings.Repeat("x", 43))
	if res, out := exchange(t, srv, form); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %v", res.StatusCode, out)
	}
	// JSON is no form.
	if res, _ := call(t, "POST", srv.URL+"/oauth/token", "application/json", `{}`); res.StatusCode != 400 {
		t.Fatalf("json token request: %d", res.StatusCode)
	}
	form.Set("code_verifier", verifier)
	// A redirect_uri that differs from the request's is refused; none at
	// all is fine, as OAuth 2.1 allows with PKCE (#112).
	form.Set("redirect_uri", claudeCallback+"?other=1")
	if res, out := exchange(t, srv, form); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("another redirect_uri: %d %v", res.StatusCode, out)
	}
	form.Del("redirect_uri")
	res, out := exchange(t, srv, form)
	access, _ := out["access_token"].(string)
	refresh, _ := out["refresh_token"].(string)
	if res.StatusCode != 200 || out["token_type"] != "Bearer" || out["expires_in"] != float64(3600) || access == "" || refresh == "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token: %d %v", res.StatusCode, out)
	}

	// The token works on /mcp, as a normal account.
	agent := connectAgent(t, srv, access)
	mustTool[map[string]any](t, agent, "list_products", nil)
	w, _ = as(h, cookie, "GET", "/api/account/oauth-grants", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"Claude","redirect_host":"claude.ai"`) || strings.Contains(w.Body.String(), `"last_used_at":null`) {
		t.Fatalf("grants: %d %s", w.Code, w.Body)
	}

	// Refreshing replaces the refresh token.
	res, out = exchange(t, srv, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {client}})
	access2, _ := out["access_token"].(string)
	refresh2, _ := out["refresh_token"].(string)
	if res.StatusCode != 200 || access2 == "" || refresh2 == "" || refresh2 == refresh {
		t.Fatalf("refresh: %d %v", res.StatusCode, out)
	}
	if status := mcpStatus(t, srv, access2); status != 200 {
		t.Fatalf("refreshed token: %d", status)
	}
	// The old one again at once: a retry of a lost answer. It gets a fresh
	// pair, and the grant stays.
	if res, out := exchange(t, srv, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {client}}); res.StatusCode != 200 || out["access_token"] == "" {
		t.Fatalf("retried refresh token: %d %v", res.StatusCode, out)
	}
	if status := mcpStatus(t, srv, access2); status != 200 {
		t.Fatalf("after a retry, the new access token: %d", status)
	}
	// Later: someone may have copied it, so the grant ends.
	execSQL(t, m.Store, `UPDATE oauth_tokens SET used_at = now() - interval '2 minutes' WHERE token_hash = $1`, hashToken(refresh))
	if res, out := exchange(t, srv, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {client}}); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("reused refresh token: %d %v", res.StatusCode, out)
	}
	if status := mcpStatus(t, srv, access2); status != 401 {
		t.Fatalf("after reuse, the new access token: %d", status)
	}
	if res, _ := exchange(t, srv, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}, "client_id": {client}}); res.StatusCode != 400 {
		t.Fatalf("after reuse, the new refresh token: %d", res.StatusCode)
	}

	// A code used twice ends its grant too.
	access3, _ := signIn(t, srv, h, cookie, client)
	v, c := pkcePair("b")
	code = allow(t, h, cookie, authorizeQuery(client, claudeCallback, c), true).Query().Get("code")
	once := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {client}, "redirect_uri": {claudeCallback}, "code_verifier": {v}}
	res, out = exchange(t, srv, once)
	first, _ := out["access_token"].(string)
	if res.StatusCode != 200 {
		t.Fatalf("first use: %d", res.StatusCode)
	}
	// Without the verifier, a used code can't end anything.
	stolen := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {client}, "redirect_uri": {claudeCallback}, "code_verifier": {strings.Repeat("z", 43)}}
	if res, _ := exchange(t, srv, stolen); res.StatusCode != 400 {
		t.Fatalf("used code without the verifier: %d", res.StatusCode)
	}
	if status := mcpStatus(t, srv, first); status != 200 {
		t.Fatalf("after a used code without the verifier: %d", status)
	}
	if res, out := exchange(t, srv, once); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("second use: %d %v", res.StatusCode, out)
	}
	// The other grant is untouched.
	if status := mcpStatus(t, srv, first); status != 401 {
		t.Fatalf("the code's own grant after its reuse: %d", status)
	}
	if status := mcpStatus(t, srv, access3); status != 200 {
		t.Fatalf("another grant: %d", status)
	}

	// A token for another /mcp (the audience) gets nothing.
	execSQL(t, m.Store, `UPDATE oauth_grants SET resource = 'https://other.example/mcp' WHERE user_id = $1`, user)
	if status := mcpStatus(t, srv, access3); status != 401 {
		t.Fatalf("other audience: %d", status)
	}
}

func TestOAuthConsentRefusals(t *testing.T) {
	srv, h, _, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	_, challenge := pkcePair("c")
	get := func(q url.Values) (int, string) {
		w, _ := as(h, cookie, "GET", "/api/oauth/authorize?"+q.Encode(), "")
		return w.Code, w.Body.String()
	}
	// An unknown app or address is answered on the page, never with a redirect.
	q := authorizeQuery("mmc_nobody", claudeCallback, challenge)
	if code, body := get(q); code != 400 || !strings.Contains(body, "oauth.client_unknown") {
		t.Fatalf("unknown client: %d %s", code, body)
	}
	q = authorizeQuery(client, "https://evil.example/cb", challenge)
	if code, body := get(q); code != 400 || !strings.Contains(body, "oauth.redirect_unknown") {
		t.Fatalf("other redirect: %d %s", code, body)
	}
	// Other mistakes go back to the app, but only with a click: the page gets
	// the address for its button.
	q = authorizeQuery(client, claudeCallback, challenge)
	q.Del("code_challenge_method")
	if code, body := get(q); code != 200 || !strings.Contains(body, `"error_redirect":"https://claude.ai/api/mcp/auth_callback?error=invalid_request`) || strings.Contains(body, `"redirect":`) {
		t.Fatalf("no PKCE: %d %s", code, body)
	}
	q = authorizeQuery(client, claudeCallback, challenge)
	q.Set("resource", "https://other.example/mcp")
	if code, body := get(q); code != 200 || !strings.Contains(body, "error=invalid_target") {
		t.Fatalf("other resource: %d %s", code, body)
	}
	if back := allow(t, h, cookie, authorizeQuery(client, claudeCallback, challenge), false); back.Query().Get("error") != "access_denied" || back.Query().Get("state") != "st4te" || back.Query().Get("code") != "" {
		t.Fatalf("Weigeren: %s", back)
	}
	// Signed out, the API needs a session.
	if w, _ := as(h, "", "GET", "/api/oauth/authorize?"+authorizeQuery(client, claudeCallback, challenge).Encode(), ""); w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}
}

func TestOAuthRegistrationRules(t *testing.T) {
	srv, _, _, _, _ := oauthApp(t)
	for _, redirect := range []string{"http://evil.example/cb", "javascript:alert(1)", "https://claude.ai/cb#x", "data:text/html,hi", "relative/path", "https://clаude.ai/cb"} {
		if res, out := registerClient(t, srv, fmt.Sprintf(`{"redirect_uris":[%q]}`, redirect)); res.StatusCode != 400 || out["error"] != "invalid_redirect_uri" {
			t.Errorf("%s: %d %v", redirect, res.StatusCode, out)
		}
	}
	// Claude Code listens on a loopback port; Cursor has its own scheme. A
	// scheme that opens a browser could send the code anywhere.
	mustRegister(t, srv, "http://localhost:33418/callback")
	mustRegister(t, srv, "cursor://anysphere.cursor-retrieval/oauth/callback")
	for _, redirect := range []string{"googlechrome://evil.example/cb", "microsoft-edge://evil.example/cb", "x-safari-https://evil.example/cb"} {
		if res, _ := registerClient(t, srv, fmt.Sprintf(`{"redirect_uris":[%q]}`, redirect)); res.StatusCode != 400 {
			t.Errorf("%s: %d", redirect, res.StatusCode)
		}
	}
	if host := redirectHost("cursor://anysphere.cursor-retrieval/oauth/callback"); host != "cursor://anysphere.cursor-retrieval" {
		t.Errorf("app scheme shows %q", host)
	}
	// A client with a secret must send it.
	res, out := registerClient(t, srv, `{"client_name":"ChatGPT","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"],"token_endpoint_auth_method":"client_secret_post"}`)
	secret, _ := out["client_secret"].(string)
	id, _ := out["client_id"].(string)
	if res.StatusCode != 201 || !strings.HasPrefix(secret, oauthSecretPrefix) {
		t.Fatalf("confidential client: %d %v", res.StatusCode, out)
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"mmr_x"}, "client_id": {id}}
	if res, out := exchange(t, srv, form); res.StatusCode != 401 || out["error"] != "invalid_client" {
		t.Fatalf("no secret: %d %v", res.StatusCode, out)
	}
	form.Set("client_secret", secret)
	if res, out := exchange(t, srv, form); res.StatusCode != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("with the secret: %d %v", res.StatusCode, out)
	}
	// Ten an hour per address.
	for i := 3; i < oauthRegistrationsPerHour; i++ {
		mustRegister(t, srv, claudeCallback)
	}
	if res, _ := registerClient(t, srv, fmt.Sprintf(`{"redirect_uris":[%q]}`, claudeCallback)); res.StatusCode != 429 {
		t.Fatalf("eleventh registration: %d", res.StatusCode)
	}
}

func TestOAuthGrantsEndWithANewPasswordAndOntkoppelen(t *testing.T) {
	srv, h, m, user, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	access, _ := signIn(t, srv, h, cookie, client)
	if status := mcpStatus(t, srv, access); status != 200 {
		t.Fatalf("token: %d", status)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/password", `{"current":"long enough pw","password":"another long pw"}`); w.Code != 200 {
		t.Fatalf("password: %d %s", w.Code, w.Body)
	}
	if status := mcpStatus(t, srv, access); status != 401 {
		t.Fatalf("after a new password: %d", status)
	}

	// Ontkoppelen on Profiel.
	cookie = sessionFor(t, m.Store, user)
	access, _ = signIn(t, srv, h, cookie, client)
	w, _ := as(h, cookie, "GET", "/api/account/oauth-grants", "")
	var out struct{ Grants []struct{ ID string } }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Grants) != 1 {
		t.Fatalf("grants: %s", w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/oauth-grants/"+out.Grants[0].ID+"/revoke", "{}"); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if status := mcpStatus(t, srv, access); status != 401 {
		t.Fatalf("after Ontkoppelen: %d", status)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/oauth-grants/"+out.Grants[0].ID+"/revoke", "{}"); w.Code != 404 {
		t.Fatalf("revoke again: %d", w.Code)
	}
}

func TestOAuthRevokeEndpoint(t *testing.T) {
	srv, h, _, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	access, refresh := signIn(t, srv, h, cookie, client)
	if res, _ := call(t, "POST", srv.URL+"/oauth/revoke", "application/x-www-form-urlencoded", url.Values{"token": {refresh}, "client_id": {client}}.Encode()); res.StatusCode != 200 {
		t.Fatalf("revoke: %d", res.StatusCode)
	}
	if status := mcpStatus(t, srv, access); status != 401 {
		t.Fatalf("after revoke: %d", status)
	}
	// A token it doesn't know gets the same answer.
	if res, _ := call(t, "POST", srv.URL+"/oauth/revoke", "application/x-www-form-urlencoded", url.Values{"token": {"mma_nothing"}, "client_id": {client}}.Encode()); res.StatusCode != 200 {
		t.Fatalf("unknown token: %d", res.StatusCode)
	}
}

func TestOAuthClientMetadataDocuments(t *testing.T) {
	st := testStore(t)
	doc := func(id string) string {
		return fmt.Sprintf(`{"client_id":%q,"client_name":"Claude","redirect_uris":[%q],"token_endpoint_auth_method":"none"}`, id, claudeCallback)
	}
	var body func(id string) (int, string)
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, text := body("https://" + r.Host + r.URL.Path)
		if status == http.StatusFound {
			http.Redirect(w, r, "/elsewhere", status)
			return
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(tls.Close)
	id := tls.URL + "/oauth/metadata.json"

	// The real fetcher refuses a server on a private address, such as this one.
	o := newOAuthServer(st, front{})
	body = func(id string) (int, string) { return 200, doc(id) }
	if _, err := o.fetchClientDocument(t.Context(), id); err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Fatalf("private address: %v", err)
	}
	if _, err := o.fetchClientDocument(t.Context(), "http://claude.ai/oauth/metadata.json"); err == nil {
		t.Fatal("http is refused")
	}
	if _, err := o.fetchClientDocument(t.Context(), "https://claude.ai/"); err == nil {
		t.Fatal("a URL without a path is refused")
	}

	// From here on the test server counts as public.
	o.http = tls.Client()
	o.anyPort = true
	o.http.CheckRedirect = publicHTTPClient().CheckRedirect
	for name, answer := range map[string]func(string) (int, string){
		"redirect":        func(string) (int, string) { return http.StatusFound, "" },
		"too big":         func(id string) (int, string) { return 200, doc(id) + strings.Repeat(" ", clientDocMax) },
		"other client_id": func(string) (int, string) { return 200, doc("https://claude.ai/other.json") },
		"a secret": func(id string) (int, string) {
			return 200, strings.Replace(doc(id), `"none"`, `"client_secret_post"`, 1)
		},
		"bad redirect URI": func(id string) (int, string) {
			return 200, strings.Replace(doc(id), claudeCallback, "http://evil.example/cb", 1)
		},
		"not found": func(string) (int, string) { return 404, "" },
	} {
		body = answer
		if _, err := o.fetchClientDocument(t.Context(), id); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	body = func(id string) (int, string) { return 200, doc(id) }
	client, err := o.client(t.Context(), id, "")
	if err != nil || client.Name != "Claude" || len(client.RedirectURIs) != 1 {
		t.Fatalf("document: %+v %v", client, err)
	}
	// Read once a day: the second time comes from the database.
	body = func(string) (int, string) { return 500, "" }
	if client, err := o.client(t.Context(), id, ""); err != nil || client.Name != "Claude" {
		t.Fatalf("cached document: %+v %v", client, err)
	}
}

func TestPublicAddr(t *testing.T) {
	for addr, public := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false, "::ffff:10.0.0.1": false,
		// Forms that carry an IPv4 address inside, and ranges no web server
		// has (#112).
		"::7f00:1": false, "::ffff:0:7f00:1": false, "64:ff9b::a9fe:a9fe": false, "64:ff9b:1::1": false,
		"2002:a9fe:a9fe::1": false, "2001::1": false, "fec0::1": false, "100::1": false, "2001:db8::1": false,
		"198.18.0.1": false, "240.0.0.1": false, "192.0.0.1": false, "203.0.113.7": false,
		"2001:4860:4860::8888": true, "1.1.1.1": true,
	} {
		if got := publicAddr(netip.MustParseAddr(addr)); got != public {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

func TestRedirectURIMatchesLoopbackOnAnyPort(t *testing.T) {
	for _, c := range []struct {
		registered, given string
		match             bool
	}{
		{claudeCallback, claudeCallback, true},
		{claudeCallback, claudeCallback + "?x=1", false},
		{"http://127.0.0.1/callback", "http://127.0.0.1:51234/callback", true},
		{"http://localhost:3000/callback", "http://localhost:4000/callback", true},
		{"http://localhost/callback", "http://localhost:4000/other", false},
		{"http://localhost/callback", "http://127.0.0.1/callback", false},
	} {
		if got := redirectURIMatches(c.registered, c.given); got != c.match {
			t.Errorf("%s vs %s: %v", c.registered, c.given, got)
		}
	}
}

func TestOAuthKeepsClientsThatGotAToestaan(t *testing.T) {
	srv, h, m, _, cookie := oauthApp(t)
	used := mustRegister(t, srv, claudeCallback)
	signIn(t, srv, h, cookie, used)
	unused := mustRegister(t, srv, claudeCallback)
	// A month later, the outbox loop cleans up; a registration no longer
	// does (#110).
	execSQL(t, m.Store, `UPDATE oauth_clients SET created_at = now() - interval '40 days', last_used_at = CASE WHEN last_used_at IS NULL THEN NULL ELSE now() - interval '40 days' END`)
	execSQL(t, m.Store, `DELETE FROM oauth_tokens`)
	execSQL(t, m.Store, `DELETE FROM oauth_grants`)
	mustRegister(t, srv, claudeCallback)
	var n int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_clients WHERE client_id = $1`, unused).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a registration deleted a client: %d %v", n, err)
	}
	if deleted, err := m.Store.DeleteUnusedOAuthClients(t.Context(), time.Now().Add(-store.OAuthClientIdle)); err != nil || deleted != 1 {
		t.Fatalf("the cleanup deleted %d, %v; want the unused one", deleted, err)
	}
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_clients WHERE client_id = $1`, used).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the used client is gone: %d %v", n, err)
	}
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_clients WHERE client_id = $1`, unused).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the unused client stays: %d %v", n, err)
	}
}

// A refresh token used twice in its grace minute leaves one chain, not two
// (#108): the newest pair works, and the refresh token of the first use ends
// the grant when it comes back.
func TestOAuthRefreshRetryLeavesOneChain(t *testing.T) {
	srv, h, _, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	_, r1 := signIn(t, srv, h, cookie, client)
	refresh := func(token string) (int, string) {
		t.Helper()
		res, out := exchange(t, srv, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {client}})
		next, _ := out["refresh_token"].(string)
		return res.StatusCode, next
	}
	status, r2 := refresh(r1)
	if status != 200 || r2 == "" {
		t.Fatalf("refresh: %d", status)
	}
	// A retry of a lost answer: the client goes on with the newest pair.
	status, r2again := refresh(r1)
	if status != 200 || r2again == "" {
		t.Fatalf("retry: %d", status)
	}
	status, r3 := refresh(r2again)
	if status != 200 || r3 == "" {
		t.Fatalf("the retry's refresh token: %d", status)
	}
	// The first answer's refresh token is the other chain: it ends the grant.
	if status, _ := refresh(r2); status != 400 {
		t.Fatalf("the first answer's refresh token: %d, want 400", status)
	}
	if status, _ := refresh(r3); status != 400 {
		t.Fatalf("after the grant ended: %d, want 400", status)
	}
}

// Two refreshes at once with the same token: both get an answer, and only one
// refresh token of the grant still works afterwards (#108).
func TestOAuthTwoRefreshesAtOnce(t *testing.T) {
	srv, h, m, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	_, r1 := signIn(t, srv, h, cookie, client)
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Go(func() {
			res, _ := call(t, "POST", srv.URL+"/oauth/token", "application/x-www-form-urlencoded",
				url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {client}}.Encode())
			statuses[i] = res.StatusCode
		})
	}
	wg.Wait()
	if statuses[0] != 200 || statuses[1] != 200 {
		t.Fatalf("two refreshes at once: %v", statuses)
	}
	var live int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_tokens WHERE kind = 'refresh' AND used_at IS NULL`).Scan(&live); err != nil || live != 1 {
		t.Fatalf("refresh tokens that still work: %d (%v), want 1", live, err)
	}
}

// A client stored before the rules of #112 is checked again when it's used:
// a redirect that starts a program of the system is refused, and its name is
// cleaned where it's shown.
func TestOAuthStoredClientsAreCheckedAgain(t *testing.T) {
	srv, h, m, _, cookie := oauthApp(t)
	_, challenge := pkcePair("s")
	execSQL(t, m.Store, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, created_at)
		VALUES ('mmc_old_bad', 'registered', 'Old', ARRAY['ms-msdt://id/PCWDiagnostic'], now()),
		       ('mmc_old_name', 'registered', E'Claude\u202e(moc.live)', ARRAY[$1], now())`, claudeCallback)
	get := func(q url.Values) (int, string) {
		w, _ := as(h, cookie, "GET", "/api/oauth/authorize?"+q.Encode(), "")
		return w.Code, w.Body.String()
	}
	if code, body := get(authorizeQuery("mmc_old_bad", "ms-msdt://id/PCWDiagnostic", challenge)); code != 400 || !strings.Contains(body, "oauth.redirect_unknown") {
		t.Fatalf("stored system scheme: %d %s", code, body)
	}
	code, body := get(authorizeQuery("mmc_old_name", claudeCallback, challenge))
	if code != 200 || !strings.Contains(body, `"client_name":"Claudemoc.live"`) {
		t.Fatalf("stored name: %d %s", code, body)
	}
	_ = srv
}

// A reuse of R1 in its grace minute, at the same moment as a refresh with the
// live R2, still leaves one chain: the grant row is locked, so the two take
// turns (#108).
func TestOAuthGraceReuseRacingALiveRefresh(t *testing.T) {
	srv, h, m, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	refresh := func(token string) string {
		res, out := call(t, "POST", srv.URL+"/oauth/token", "application/x-www-form-urlencoded",
			url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {client}}.Encode())
		next, _ := out["refresh_token"].(string)
		if res.StatusCode != 200 {
			return ""
		}
		return next
	}
	for round := range 5 {
		_, r1 := signIn(t, srv, h, cookie, client)
		r2 := refresh(r1)
		if r2 == "" {
			t.Fatalf("round %d: first refresh failed", round)
		}
		var grant string
		if err := m.Store.DB.QueryRow(t.Context(), `SELECT grant_id FROM oauth_tokens WHERE token_hash = $1`, hashToken(r2)).Scan(&grant); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(func() { refresh(r1) })
		wg.Go(func() { refresh(r2) })
		wg.Wait()
		// One chain is left, or the grant ended: the request that came second
		// found its token retired and counted it as reuse.
		var live, grants int
		if err := m.Store.DB.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM oauth_tokens WHERE grant_id = $1 AND kind = 'refresh' AND used_at IS NULL),
			(SELECT count(*) FROM oauth_grants WHERE id = $1)`, grant).Scan(&live, &grants); err != nil {
			t.Fatal(err)
		}
		if grants == 1 && live != 1 || grants == 0 && live != 0 {
			t.Fatalf("round %d: grant %d, %d refresh tokens still work; want one chain, or no grant", round, grants, live)
		}
	}
}

// Registrations are counted per IPv6 /48, so rotating the /64 doesn't reset
// the limit (#110).
func TestOAuthRegistrationsCountAnIPv6Network(t *testing.T) {
	_, h, m, _, _ := oauthApp(t)
	execSQL(t, m.Store, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at)
		SELECT 'mmc_seed_' || i, 'registered', 'Seed', ARRAY['https://app.example/cb'], '2001:db8:1::/48', now()
		FROM generate_series(1, $1::int) AS i`, oauthRegistrationsPerHour)
	register := func(remote string) int {
		r := httptest.NewRequest("POST", "http://localhost/oauth/register", strings.NewReader(`{"client_name":"X","redirect_uris":["https://app.example/cb"]}`))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := register("[2001:db8:1:77::1]:4000"); got != http.StatusTooManyRequests {
		t.Fatalf("another /64 of a full /48: %d, want 429", got)
	}
	if got := register("[2001:db8:2::1]:4000"); got != http.StatusCreated {
		t.Fatalf("another /48: %d, want 201", got)
	}
}

// A refresh whose token is retired while it waits for the grant's lock gets
// invalid_grant, not a new pair (#108). The test holds the lock itself, retires
// the token, and lets the refresh go on.
func TestOAuthRefreshRetiredWhileWaiting(t *testing.T) {
	srv, h, m, _, cookie := oauthApp(t)
	client := mustRegister(t, srv, claudeCallback)
	_, r1 := signIn(t, srv, h, cookie, client)
	var grant string
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT grant_id FROM oauth_tokens WHERE token_hash = $1`, hashToken(r1)).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	tx, err := m.Store.DB.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM oauth_grants WHERE id = $1 FOR UPDATE`, grant); err != nil {
		t.Fatal(err)
	}
	status := make(chan int, 1)
	go func() {
		res, _ := call(t, "POST", srv.URL+"/oauth/token", "application/x-www-form-urlencoded",
			url.Values{"grant_type": {"refresh_token"}, "refresh_token": {r1}, "client_id": {client}}.Encode())
		status <- res.StatusCode
	}()
	// Wait until the refresh waits on the lock.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND datname = current_database()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the refresh never waited for the grant's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := tx.Exec(t.Context(), `UPDATE oauth_tokens SET used_at = 'epoch' WHERE token_hash = $1`, hashToken(r1)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := <-status; got != http.StatusBadRequest {
		t.Fatalf("a refresh with a token retired while it waited: %d, want 400", got)
	}
}

// Registrations sent at the same moment can't pass the limit: the count and
// the insert happen under one lock per address (#110).
func TestOAuthRegistrationBurstStaysUnderTheLimit(t *testing.T) {
	_, h, m, _, _ := oauthApp(t)
	room := 3
	execSQL(t, m.Store, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at)
		SELECT 'mmc_seed_' || i, 'registered', 'Seed', ARRAY['https://app.example/cb'], '203.0.113.5', now()
		FROM generate_series(1, $1::int) AS i`, oauthRegistrationsPerHour-room)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", "http://localhost/oauth/register", strings.NewReader(`{"client_name":"X","redirect_uris":["https://app.example/cb"]}`))
			r.RemoteAddr = "203.0.113.5:4000"
			r.Header.Set("Content-Type", "application/json")
			h.ServeHTTP(httptest.NewRecorder(), r)
		})
	}
	wg.Wait()
	var n int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM oauth_clients WHERE registered_by = '203.0.113.5'`).Scan(&n); err != nil || n != oauthRegistrationsPerHour {
		t.Fatalf("%d clients registered (%v), want exactly %d", n, err, oauthRegistrationsPerHour)
	}
}

// Registration stops while oauthUnusedClients registered in the last 24 hours
// were never used, whatever address they came from (#110); older ones and
// used ones don't count.
func TestOAuthRegistrationsStopAtTheUnusedCap(t *testing.T) {
	srv, _, m, _, _ := oauthApp(t)
	execSQL(t, m.Store, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at)
		SELECT 'mmc_seed_' || i, 'registered', 'Seed', ARRAY['https://app.example/cb'], '198.51.100.' || (i % 200), now() - interval '1 hour'
		FROM generate_series(1, $1::int) AS i`, oauthUnusedClients-1)
	// Old unused ones and a used one don't count.
	execSQL(t, m.Store, `INSERT INTO oauth_clients (client_id, kind, name, redirect_uris, registered_by, created_at, last_used_at)
		VALUES ('mmc_old', 'registered', 'Old', ARRAY['https://app.example/cb'], '198.51.100.1', now() - interval '25 hours', NULL),
		       ('mmc_used', 'registered', 'Used', ARRAY['https://app.example/cb'], '198.51.100.1', now(), now())`)
	mustRegister(t, srv, claudeCallback)
	res, out := registerClient(t, srv, `{"client_name":"X","redirect_uris":["https://app.example/cb"]}`)
	if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" || out["error"] != "invalid_request" {
		t.Fatalf("past the cap: %d %v %q, want 429 invalid_request with Retry-After", res.StatusCode, out, res.Header.Get("Retry-After"))
	}
}

// A redirect URI longer than oauthRedirectURIMax is refused (#110).
func TestOAuthRegistrationRefusesALongRedirect(t *testing.T) {
	srv, _, _, _, _ := oauthApp(t)
	long := "https://app.example/" + strings.Repeat("a", oauthRedirectURIMax)
	if res, _ := registerClient(t, srv, fmt.Sprintf(`{"client_name":"X","redirect_uris":[%q]}`, long)); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a %d-character redirect: %d, want 400", len(long), res.StatusCode)
	}
	fits := "https://app.example/" + strings.Repeat("a", oauthRedirectURIMax-len("https://app.example/"))
	mustRegister(t, srv, fits)
}
