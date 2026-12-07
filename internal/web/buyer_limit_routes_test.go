package web

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/store"
)

// A key stops the buyer and never lets it go on; the browser does both, and
// an admin's switches answer as the API says (#83).
func TestBuyerLimitRoutes(t *testing.T) {
	srv, h, m, user, cookie := agentApp(t)
	st := m.Store
	ctx := t.Context()
	buyerAdmin(t, st, user)
	status := func() store.BuyerStatus {
		t.Helper()
		w, _ := as(h, cookie, "GET", "/api/buyer", "")
		var out store.BuyerStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("status: %d %s", w.Code, w.Body)
		}
		return out
	}
	if s := status(); !s.On || s.Caps.OpenCap != store.DefaultOpen || s.Caps.MessagesCap != store.DefaultMessagesADay {
		t.Fatalf("on: %+v", s)
	}

	agent := connectAgent(t, srv, newKey(t, h, cookie))
	if text, failed := callTool(t, agent, "stop_buyer", nil); failed || !strings.Contains(text, `"stopped":true`) {
		t.Fatalf("a key's stop: %v %s", failed, text)
	}
	if s := status(); s.On || !s.Stopped || s.StoppedVia != store.ViaMCP {
		t.Fatalf("after the key's stop: %+v", s)
	}
	// A key reaches no route that lets the buyer go on: they are admin
	// routes, and a key acts as a normal account.
	if _, err := st.ResumeBuyer(ctx, user, store.ViaDashboard, 0, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	if text, failed := callTool(t, agent, "stop_buyer", nil); failed {
		t.Fatalf("stop again: %s", text)
	}
	if w, _ := as(h, cookie, "POST", "/api/buyer/resume", "{}"); w.Code != 200 {
		t.Fatalf("resume in the browser: %d %s", w.Code, w.Body)
	}
	if s := status(); !s.On {
		t.Fatalf("after the resume: %+v", s)
	}

	// The admin's switch for another account.
	other, err := st.CreateAccount("gewoon@voorbeeld.nl", adminPassword, i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := as(h, cookie, "PUT", "/api/admin/accounts/"+other+"/buyer", `{"on": true}`); w.Code != 403 || codeOf(w) != "buyer.off" {
		t.Fatalf("switch on a normal account: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "PUT", "/api/admin/accounts/"+other+"/buyer", `{}`); w.Code != 400 || codeOf(w) != "buyer.switch_invalid" {
		t.Fatalf("no on: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, sessionFor(t, st, other), "POST", "/api/admin/buyer/stop", "{}"); w.Code != 403 {
		t.Fatalf("a normal account's stop for everyone: %d", w.Code)
	}
	if w, _ := as(h, cookie, "POST", "/api/admin/buyer/stop", "{}"); w.Code != 204 {
		t.Fatalf("stop for everyone: %d %s", w.Code, w.Body)
	}
	if s := status(); s.On || !s.StoppedForAll {
		t.Fatalf("stopped for everyone: %+v", s)
	}
	if w, _ := as(h, cookie, "POST", "/api/admin/buyer/resume", "{}"); w.Code != 204 {
		t.Fatalf("resume for everyone: %d %s", w.Code, w.Body)
	}

	// A product's pause: its owner only.
	watch, err := st.CreateWatch(ctx, st.Queries, manualTestConfig(), user)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := as(h, cookie, "POST", "/api/watches/"+watch+"/buyer/pause", "{}"); w.Code != 204 {
		t.Fatalf("pause a product: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/watches/01a1f0bb-0000-7000-8000-000000000000/buyer/pause", "{}"); w.Code != 404 {
		t.Fatalf("an unknown product: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/watches/"+watch+"/buyer/resume", "{}"); w.Code != 204 {
		t.Fatalf("resume a product: %d %s", w.Code, w.Body)
	}
}
