package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// agentPost is a request from an AI agent: JSON, no cookie, no CSRF token.
func agentPost(h http.Handler, path, body string, header ...string) (*httptest.ResponseRecorder, map[string]any) {
	r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// codeIn is the code of the newest code email to address, and its text.
func codeIn(t *testing.T, m *monitor.Manager, address string) (code, text string) {
	t.Helper()
	emails := signupEmails(t, m, address, "signup_code")
	if len(emails) == 0 {
		t.Fatalf("no code email to %s", address)
	}
	text = emails[len(emails)-1]
	c := codePattern.FindStringSubmatch(text)
	if c == nil {
		t.Fatalf("no code in %q", text)
	}
	return c[1], text
}

func TestAgentSignUpMakesAnAccountWithoutAPassword(t *testing.T) {
	h, m := signupApp(t)
	w, out := agentPost(h, "/agent/sign-up", `{"email":"nieuw@voorbeeld.nl","accepted_terms":true,"agent":"Claude Code","language":"nl"}`)
	if w.Code != 202 || out["email"] != "n•••@voorbeeld.nl" || out["message"] != "Er is een code gestuurd naar n•••@voorbeeld.nl. Hij werkt één uur." {
		t.Fatalf("sign-up: %d %v", w.Code, out)
	}
	code, text := codeIn(t, m, "nieuw@voorbeeld.nl")
	if !strings.Contains(text, "Welkom bij Marktplaats Monitor") || !strings.Contains(text, "Deze code is gevraagd via een AI-agent (Claude Code).") || strings.Contains(text, "account-bevestigen") {
		t.Fatalf("the email: %s", text)
	}
	if usersWith(t, m, "nieuw@voorbeeld.nl") != 0 {
		t.Fatal("the account exists before the code")
	}
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	if w, out := agentPost(h, "/agent/confirm", `{"email":"nieuw@voorbeeld.nl","code":"`+wrong+`"}`); w.Code != 400 || out["tries_left"] != float64(4) {
		t.Fatalf("wrong code: %d %v", w.Code, out)
	}
	w, out = agentPost(h, "/agent/confirm", `{"email":"nieuw@voorbeeld.nl","code":"`+code+`"}`)
	key, _ := out["key"].(string)
	setup, _ := out["setup"].(map[string]any)
	if w.Code != 200 || !strings.HasPrefix(key, mcpKeyPrefix) || out["new_account"] != true || !strings.Contains(setup["claude_code"].(string), "Bearer "+key) || !strings.Contains(out["message"].(string), "Account gemaakt") {
		t.Fatalf("confirm: %d %v", w.Code, out)
	}
	var passwordSet bool
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT password_set FROM users WHERE email = 'nieuw@voorbeeld.nl'`).Scan(&passwordSet); err != nil || passwordSet {
		t.Fatalf("password_set: %v %v", passwordSet, err)
	}
	// The key works on /mcp.
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	mustTool[map[string]any](t, connectAgent(t, srv, key), "list_products", nil)
	// The same code again does nothing.
	if w, _ := agentPost(h, "/agent/confirm", `{"email":"nieuw@voorbeeld.nl","code":"`+code+`"}`); w.Code != 410 {
		t.Fatalf("code again: %d", w.Code)
	}
}

func TestAgentSignInToAnAccountThatExists(t *testing.T) {
	h, m := signupApp(t)
	if _, err := m.Store.CreateAccount("ik@voorbeeld.nl", "long enough pw", i18n.NL); err != nil {
		t.Fatal(err)
	}
	// The same answer as for a new address.
	w, out := agentPost(h, "/agent/sign-up", `{"email":"ik@voorbeeld.nl","accepted_terms":true,"agent":"Codex"}`)
	if w.Code != 202 || out["email"] != "i•••@voorbeeld.nl" {
		t.Fatalf("sign-up: %d %v", w.Code, out)
	}
	code, text := codeIn(t, m, "ik@voorbeeld.nl")
	if !strings.Contains(text, "Je code om in te loggen bij Marktplaats Monitor is:") || !strings.Contains(text, "AI-agent (Codex)") {
		t.Fatalf("the email: %s", text)
	}
	w, out = agentPost(h, "/agent/confirm", `{"email":"ik@voorbeeld.nl","code":"`+code[:3]+" "+code[3:]+`"}`)
	if w.Code != 200 || out["new_account"] != false || !strings.Contains(out["message"].(string), "Je bent ingelogd") {
		t.Fatalf("confirm: %d %v", w.Code, out)
	}
	if usersWith(t, m, "ik@voorbeeld.nl") != 1 {
		t.Fatal("a second account")
	}
	// The password still works.
	if _, ok := m.Store.CheckSignIn("ik@voorbeeld.nl", "long enough pw"); !ok {
		t.Fatal("the password stopped working")
	}
	// A blocked account learns so, after the right code.
	execSQL(t, m.Store, `UPDATE code_limits SET since = since - interval '61 seconds' WHERE key LIKE 'gap-n:%|ik@voorbeeld.nl'`)
	agentPost(h, "/agent/sign-up", `{"email":"ik@voorbeeld.nl","accepted_terms":true}`)
	code, _ = codeIn(t, m, "ik@voorbeeld.nl")
	execSQL(t, m.Store, `UPDATE users SET blocked_at = now() WHERE email = 'ik@voorbeeld.nl'`)
	if w, out := agentPost(h, "/agent/confirm", `{"email":"ik@voorbeeld.nl","code":"`+code+`"}`); w.Code != 403 || out["code"] != "account.blocked" {
		t.Fatalf("blocked: %d %v", w.Code, out)
	}
}

func TestAgentSignUpRefusals(t *testing.T) {
	h, m := signupApp(t)
	for name, c := range map[string]struct {
		body, origin string
		status       int
		code         string
	}{
		"no yes to the terms": {`{"email":"a@voorbeeld.nl","accepted_terms":false}`, "", 400, "code.terms"},
		"not an address":      {`{"email":"nope","accepted_terms":true}`, "", 400, "account.email_invalid"},
		"a page elsewhere":    {`{"email":"a@voorbeeld.nl","accepted_terms":true}`, "https://evil.example", 403, "web.cross_origin"},
		"an unknown field":    {`{"email":"a@voorbeeld.nl","accepted_terms":true,"password":"x"}`, "", 400, "web.json_invalid"},
	} {
		w, out := agentPost(h, "/agent/sign-up", c.body, "Origin", c.origin)
		if c.origin == "" {
			w, out = agentPost(h, "/agent/sign-up", c.body)
		}
		if w.Code != c.status || out["code"] != c.code {
			t.Errorf("%s: %d %v", name, w.Code, out)
		}
	}
	// English when the agent asks for it.
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"b@voorbeeld.nl","accepted_terms":false,"language":"en"}`); w.Code != 400 || !strings.HasPrefix(out["error"].(string), "Read the terms") {
		t.Fatalf("english: %d %v", w.Code, out)
	}
	// A minute between two codes.
	if w, _ := agentPost(h, "/agent/sign-up", `{"email":"c@voorbeeld.nl","accepted_terms":true}`); w.Code != 202 {
		t.Fatalf("first code: %d", w.Code)
	}
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"c@voorbeeld.nl","accepted_terms":true}`); w.Code != 429 || out["retry_after"] == nil {
		t.Fatalf("second code at once: %d %v", w.Code, out)
	}
	if w, _ := agentPost(h, "/agent/confirm", `{"email":"nobody@voorbeeld.nl","code":"123456"}`); w.Code != 410 {
		t.Fatalf("no code asked: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "http://localhost/agent/sign-up", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 405 {
		t.Fatalf("GET: %d", rec.Code)
	}
	// While email is off there is no code to send.
	m.Store.MailOff = true
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"d@voorbeeld.nl","accepted_terms":true}`); w.Code != 503 || out["code"] != "mail.off" {
		t.Fatalf("email off: %d %v", w.Code, out)
	}
}

func TestAgentNameInTheEmail(t *testing.T) {
	for raw, want := range map[string]string{
		"Claude Code": "Claude Code", "claude-code/2.1": "Claude", "  Codex  ": "Codex", "OpenAI Codex CLI": "Codex",
		"mm-helpdesk.com bel 0201234567": "", "<b>Evil</b>": "", "": "",
	} {
		if got := agentName(raw); got != want {
			t.Errorf("%q: %q", raw, got)
		}
	}
}

func TestCodeSignInLimitsAndAdmins(t *testing.T) {
	h, m := signupApp(t)
	// An admin gets the same answer, but no code, and a code wouldn't open it.
	admin, err := m.Store.CreateAccount("baas@voorbeeld.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, admin)
	if w, _ := agentPost(h, "/agent/sign-up", `{"email":"baas@voorbeeld.nl","accepted_terms":true}`); w.Code != 202 {
		t.Fatalf("admin sign-up: %d", w.Code)
	}
	if n := len(signupEmails(t, m, "baas@voorbeeld.nl", "signup_code")); n != 0 {
		t.Fatalf("an admin got %d code emails", n)
	}
	// The day's wrong codes close the code sign-in for that address.
	execSQL(t, m.Store, `INSERT INTO code_limits (key, count, since) VALUES ('wrong:dicht@voorbeeld.nl', $1, now())`, store.WrongCodesPerDay)
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"Dicht@voorbeeld.nl","accepted_terms":true}`); w.Code != 429 || out["code"] != "code.locked" {
		t.Fatalf("locked address: %d %v", w.Code, out)
	}
	// A network that guessed too often locks itself out; another network
	// still gets in.
	agentPost(h, "/agent/sign-up", `{"email":"open@voorbeeld.nl","accepted_terms":true}`)
	code, _ := codeIn(t, m, "open@voorbeeld.nl")
	execSQL(t, m.Store, `INSERT INTO code_limits (key, count, since) VALUES ('wrong-net:192.0.2.0/24', 50, now())`)
	if w, out := agentPost(h, "/agent/confirm", `{"email":"open@voorbeeld.nl","code":"`+code+`"}`); w.Code != 429 || out["code"] != "code.locked" {
		t.Fatalf("locked network: %d %v", w.Code, out)
	}
	execSQL(t, m.Store, `UPDATE code_limits SET key = 'wrong-net:198.51.100.0/24' WHERE key = 'wrong-net:192.0.2.0/24'`)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	agentPost(h, "/agent/confirm", `{"email":"open@voorbeeld.nl","code":"`+wrong+`"}`)
	var mine, all int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT (SELECT count FROM code_limits WHERE key = 'wrong:open@voorbeeld.nl'), (SELECT count FROM code_limits WHERE key = 'wrong:*')`).Scan(&mine, &all); err != nil || mine != 1 || all != 1 {
		t.Fatalf("a wrong code counts: %d %d %v", mine, all, err)
	}
	// The day's code emails per address, a sign-up's included.
	execSQL(t, m.Store, `INSERT INTO code_limits (key, count, since) VALUES ('sent:veel@voorbeeld.nl', $1, now())`, store.CodesPerDay)
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"veel@voorbeeld.nl","accepted_terms":true}`); w.Code != 429 || out["code"] != "code.day_limit" {
		t.Fatalf("a code past the day's: %d %v", w.Code, out)
	}
	if w := newBrowser(h, "nl").post("/api/signup", `{"email":"veel@voorbeeld.nl","password":"long enough pw"}`); w.Code != 429 || !strings.Contains(w.Body.String(), "code.day_limit") {
		t.Fatalf("a sign-up past the day's codes: %d %s", w.Code, w.Body)
	}
}

func TestCodeSignInOnTheWebAndAFirstPassword(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	if w := b.post("/api/code/start", `{"email":"web@voorbeeld.nl","accepted_terms":true}`); w.Code != 202 {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	code, text := codeIn(t, m, "web@voorbeeld.nl")
	if !strings.Contains(text, "Vul hem in op de pagina waar je om de code vroeg.") || strings.Contains(text, "AI-agent") {
		t.Fatalf("the email: %s", text)
	}
	w := b.post("/api/code/verify", `{"email":"web@voorbeeld.nl","code":"`+code+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"authenticated":true`) || b.cookies[sessionCookie] == "" {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
	cookie := b.cookies[sessionCookie]
	if w, _ := as(h, cookie, "GET", "/api/account", ""); !strings.Contains(w.Body.String(), `"password_set":false`) {
		t.Fatalf("account: %s", w.Body)
	}
	// A key made before the first password keeps working after it.
	newKey(t, h, cookie)
	if w, _ := as(h, cookie, "POST", "/api/account/password/first", `{"password":"short"}`); w.Code != 400 {
		t.Fatalf("short password: %d", w.Code)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/password/first", `{"password":"long enough pw"}`); w.Code != 200 {
		t.Fatalf("first password: %d %s", w.Code, w.Body)
	}
	// Refused before the hash, as often as it's asked, and not counted as a
	// sign-in attempt (#103).
	hashes := store.PasswordHashes()
	for range 2 * loginAttempts {
		if w, _ := as(h, cookie, "POST", "/api/account/password/first", `{"password":"another long pw"}`); w.Code != 409 {
			t.Fatalf("a second first password: %d", w.Code)
		}
	}
	if n := store.PasswordHashes() - hashes; n != 0 {
		t.Fatalf("a first password for an account with one ran %d hashes, want 0", n)
	}
	var keys int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM mcp_keys k JOIN users u ON u.id = k.user_id WHERE u.email = 'web@voorbeeld.nl'`).Scan(&keys); err != nil || keys != 1 {
		t.Fatalf("keys: %d %v", keys, err)
	}
	if w, _ := as(h, cookie, "GET", "/api/account", ""); !strings.Contains(w.Body.String(), `"password_set":true`) {
		t.Fatalf("account after: %s", w.Body)
	}
	// The address hears about it, as with a changed password.
	if n := len(signupEmails(t, m, "web@voorbeeld.nl", "password_changed")); n != 1 {
		t.Fatalf("password emails: %d", n)
	}
	if _, ok := m.Store.CheckSignIn("web@voorbeeld.nl", "long enough pw"); !ok {
		t.Fatal("the new password doesn't work")
	}
}

// A burst of first passwords at once, before the first one lands, counts as
// sign-in attempts: at most loginAttempts of them are hashed (#103).
func TestFirstPasswordBurstIsLimited(t *testing.T) {
	roomyHashes(t)
	m := testManager(t)
	user, err := m.Store.CreateAccount("burst@example.com", "a random password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET password_set = false WHERE id = $1`, user)
	cookie := sessionFor(t, m.Store, user)
	h := AppHandler(m)
	hashes := store.PasswordHashes()
	codes := make([]int, 3*loginAttempts)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			w, _ := as(h, cookie, "POST", "/api/account/password/first", fmt.Sprintf(`{"password":"burst password %d"}`, i))
			codes[i] = w.Code
		})
	}
	wg.Wait()
	count := map[int]int{}
	for _, code := range codes {
		count[code]++
	}
	if n := store.PasswordHashes() - hashes; count[200] != 1 || n > loginAttempts {
		t.Fatalf("answers %v and %d hashes, want one 200 and at most %d hashes", count, n, loginAttempts)
	}
}

func TestNetworkKey(t *testing.T) {
	for ip, want := range map[string]string{
		"192.0.2.77": "192.0.2.0/24", "::ffff:192.0.2.77": "192.0.2.0/24",
		"2001:db8:1234:5678::1": "2001:db8:1234::/48", "nonsense": "nonsense",
	} {
		if got := networkKey(ip); got != want {
			t.Errorf("%s: %s", ip, got)
		}
	}
}
