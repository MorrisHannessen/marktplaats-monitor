package web

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
)

// reauthState is GET /api/account/reauth.
func reauthState(t *testing.T, w interface{ Bytes() []byte }) (fresh bool, password bool) {
	t.Helper()
	var out struct {
		FreshUntil *string `json:"fresh_until"`
		Password   bool    `json:"password"`
	}
	if err := json.Unmarshal(w.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.FreshUntil != nil, out.Password
}

// A session that hasn't proved it's the owner lately makes no key and lets
// no app in until it types the password (#107).
func TestReauthWithThePassword(t *testing.T) {
	roomyHashes(t)
	_, h, m, user, _ := agentApp(t)
	stale := staleSessionFor(t, m.Store, user)
	w, _ := as(h, stale, "POST", "/api/account/mcp-keys", "{}")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "account.reauth_needed") {
		t.Fatalf("a key without proof: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "GET", "/api/account/reauth", "")
	if fresh, password := reauthState(t, w.Body); w.Code != 200 || fresh || !password {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"password":"not my password"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "account.wrong_password") {
		t.Fatalf("a wrong password: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{}`)
	if w.Code != 400 {
		t.Fatalf("nothing typed: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"password":"long enough pw"}`)
	if fresh, _ := reauthState(t, w.Body); w.Code != 200 || !fresh {
		t.Fatalf("the right password: %d %s", w.Code, w.Body)
	}
	newKey(t, h, stale)
}

// Toestaan for a valid request needs proof; Weigeren doesn't.
func TestOAuthToestaanNeedsProof(t *testing.T) {
	roomyHashes(t)
	srv, h, m, user, _ := oauthApp(t)
	stale := staleSessionFor(t, m.Store, user)
	client := mustRegister(t, srv, claudeCallback)
	_, challenge := pkcePair("p")
	body, _ := json.Marshal(map[string]any{"query": "?" + authorizeQuery(client, claudeCallback, challenge).Encode(), "allow": true})
	w, _ := as(h, stale, "POST", "/api/oauth/authorize", string(body))
	if w.Code != 403 || !strings.Contains(w.Body.String(), "account.reauth_needed") {
		t.Fatalf("a Toestaan without proof: %d %s", w.Code, w.Body)
	}
	if n, err := m.Store.Queries.ListUserOAuthGrants(t.Context(), user); err != nil || len(n) != 0 {
		t.Fatalf("grants after a refused Toestaan: %v %v", n, err)
	}
	if back := allow(t, h, stale, authorizeQuery(client, claudeCallback, challenge), false); back.Query().Get("error") != "access_denied" {
		t.Fatalf("Weigeren: %s", back)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"password":"long enough pw"}`)
	if w.Code != 200 {
		t.Fatalf("proof: %d %s", w.Code, w.Body)
	}
	if back := allow(t, h, stale, authorizeQuery(client, claudeCallback, challenge), true); back.Query().Get("code") == "" {
		t.Fatalf("Toestaan with proof: %s", back)
	}
}

var spacedCode = regexp.MustCompile(`\b(\d{3}) (\d{3})\b`)

// An account made with a code proves it with an emailed code, then sets its
// first password.
func TestReauthWithACodeForTheFirstPassword(t *testing.T) {
	roomyHashes(t)
	m := testManager(t)
	h := AppHandler(m)
	user, err := m.Store.CreateAccount("code@voorbeeld.nl", "a random password", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET password_set = false WHERE id = $1`, user)
	stale := staleSessionFor(t, m.Store, user)
	w, _ := as(h, stale, "POST", "/api/account/password/first", `{"password":"my first password"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "account.reauth_needed") {
		t.Fatalf("a first password without proof: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth/code", "{}")
	if w.Code != 204 {
		t.Fatalf("send a code: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth/code", "{}")
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("a second code at once: %d %s", w.Code, w.Body)
	}
	texts := emailTexts(t, m, user)
	match := spacedCode.FindStringSubmatch(texts[len(texts)-1])
	if match == nil {
		t.Fatalf("no code in %q", texts[len(texts)-1])
	}
	wrong := "000000"
	if match[1]+match[2] == wrong {
		wrong = "111111"
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"code":"`+wrong+`"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"tries_left":4`) {
		t.Fatalf("a wrong code: %d %s", w.Code, w.Body)
	}
	// A locked-out IP gets no code checked, not even the right one.
	for range loginAttempts {
		as(h, stale, "POST", "/api/account/reauth", `{"password":"not my password"}`)
	}
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"code":"`+match[1]+match[2]+`"}`)
	if w.Code != 429 {
		t.Fatalf("a code from a locked-out IP: %d %s", w.Code, w.Body)
	}
	execSQL(t, m.Store, `DELETE FROM login_attempts`)
	w, _ = as(h, stale, "POST", "/api/account/reauth", `{"code":"`+match[1]+" "+match[2]+`"}`)
	if fresh, password := reauthState(t, w.Body); w.Code != 200 || !fresh || password {
		t.Fatalf("the right code: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, stale, "POST", "/api/account/password/first", `{"password":"my first password"}`)
	if w.Code != 200 {
		t.Fatalf("the first password with proof: %d %s", w.Code, w.Body)
	}
}
