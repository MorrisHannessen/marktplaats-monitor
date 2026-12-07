package web

import (
	"context"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// A linked chat can approve what the AI buyer spends and outlives the
// session: the browser makes a link code only with proof from the last
// minutes (#158).
func TestTelegramLinkNeedsProof(t *testing.T) {
	roomyHashes(t)
	_, h, m, user, _ := agentApp(t)
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	stale := staleSessionFor(t, m.Store, user)
	w, _ := as(h, stale, "POST", "/api/account/telegram/link", `{}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), `"code":"account.reauth_needed"`) {
		t.Fatalf("a link code without proof: %d %s", w.Code, w.Body)
	}
	if w, _ = as(h, stale, "POST", "/api/account/reauth", `{"password":"long enough pw"}`); w.Code != 200 {
		t.Fatalf("proof: %d %s", w.Code, w.Body)
	}
	if w, _ = as(h, stale, "POST", "/api/account/telegram/link", `{}`); w.Code != 201 || !strings.Contains(w.Body.String(), "https://t.me/TestBot?start=") {
		t.Fatalf("a link code with proof: %d %s", w.Code, w.Body)
	}
}

// An agent's link_telegram works with a key and with an app (OAuth), and makes
// no code for a key or app that ended, nor without one (#158).
func TestMCPLinkTelegramNeedsWorkingAccess(t *testing.T) {
	srv, h, m, user, cookie := oauthApp(t)
	if _, err := m.Store.SaveTelegramToken(t.Context(), "123:FAKE_SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	access, _ := signIn(t, srv, h, cookie, mustRegister(t, srv, claudeCallback))
	for name, token := range map[string]string{"key": newKey(t, h, cookie), "app": access} {
		if text, failed := callTool(t, connectAgent(t, srv, token), "link_telegram", nil); failed || !strings.Contains(text, "https://t.me/TestBot?start=") {
			t.Fatalf("%s: no link: %v %s", name, failed, text)
		}
	}

	// call, as addTool runs it, with a key that was revoked meanwhile or none.
	gate := newAuthGate(m.Store, front{})
	tools := &mcpTools{rt: appRoutes(m, gate), fleet: monitor.NewFleet(m), st: m.Store, now: time.Now}
	account := store.Account{ID: user, Email: "ik@voorbeeld.nl", Role: store.RoleUser, Language: i18n.NL}
	keys, err := m.Store.Queries.ListMCPKeys(t.Context(), user)
	if err != nil || len(keys) != 1 {
		t.Fatalf("keys: %v %v", keys, err)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/mcp-keys/"+keys[0].ID+"/revoke", `{}`); w.Code != 200 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	// Ontkoppelen of the app ends the link code it made.
	if _, _, err := m.Store.NewTelegramCodeForAgent(t.Context(), user, store.AgentCred{GrantID: grantOf(t, m, user)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if w, _ := as(h, cookie, "POST", "/api/account/oauth-grants/"+grantOf(t, m, user)+"/revoke", `{}`); w.Code != 200 {
		t.Fatalf("app revoke: %d %s", w.Code, w.Body)
	}
	var open int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM telegram_link_codes WHERE user_id = $1 AND used_at IS NULL`, user).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d link codes after the app's revoke: %v", open, err)
	}
	for name, cred := range map[string]store.AgentCred{"revoked key": {KeyID: keys[0].ID}, "none": {}} {
		err := tools.call(withAgentCred(context.Background(), cred), account, "POST", "/api/account/telegram/link", nil, nil)
		if re, ok := err.(*routeError); !ok || re.Status != 401 || !strings.Contains(re.Text, "is ingetrokken") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func grantOf(t *testing.T, m *monitor.Manager, user string) string {
	t.Helper()
	grants, err := m.Store.Queries.ListUserOAuthGrants(t.Context(), user)
	if err != nil || len(grants) != 1 {
		t.Fatalf("grants: %v %v", grants, err)
	}
	return grants[0].ID
}
