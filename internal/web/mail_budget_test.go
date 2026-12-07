package web

import (
	"net/http"
	"testing"
	"time"

	"marktplaats-monitor/internal/store"
)

// fillMailBudget gives the store a budget of 4 an hour and 8 a day, with sent
// of this hour's already used.
func fillMailBudget(t *testing.T, s *store.Store, sent int) {
	t.Helper()
	s.MailBudget = store.MailBudget{Hour: 4, Day: 8}
	execSQL(t, s, `INSERT INTO mail_budget (starts_at, sent) VALUES (date_trunc('hour', now()), $1)`, sent)
}

func refusedToday(t *testing.T, s *store.Store) int {
	t.Helper()
	u, err := s.MailBudgetUsage(t.Context(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return int(u.DayRefused)
}

// With the budget used up, everything that sends an email answers 429
// mail.budget, the same for an address with an account and one without, and
// queues nothing (#106).
func TestMailBudgetRefusesWhatSendsEmail(t *testing.T) {
	_, m, _, adminCookie, user := adminApp(t)
	t.Setenv("CONTACT_EMAIL", "contact@monitor.example")
	h := AppHandler(m)
	cookie := sessionFor(t, m.Store, user)
	fillMailBudget(t, m.Store, 4)
	calls := []struct{ cookie, path, body string }{
		{"", "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`},
		{"", "/api/password-reset", `{"email":"niemand@voorbeeld.nl"}`},
		{"", "/api/signup", `{"email":"ik@voorbeeld.nl","password":"long enough pw"}`},
		{"", "/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"long enough pw"}`},
		{"", "/api/code/start", `{"email":"ik@voorbeeld.nl","accepted_terms":true}`},
		{"", "/api/code/start", `{"email":"niemand@voorbeeld.nl","accepted_terms":true}`},
		{cookie, "/api/account/email", `{"email":"nieuw@voorbeeld.nl","password":"old password 123"}`},
		{cookie, "/api/account/email/resend", `{}`},
		{adminCookie, "/api/admin/accounts/" + user + "/reset", `{}`},
		{"", "/api/contact", `{"email":"bezoeker@voorbeeld.nl","message":"Een goede vraag.","website":""}`},
	}
	for _, call := range calls {
		w, _ := as(h, call.cookie, "POST", call.path, call.body)
		if w.Code != http.StatusTooManyRequests || codeOf(w) != "mail.budget" || w.Header().Get("Retry-After") != "3600" {
			t.Errorf("%s %s: %d %s", call.path, call.body, w.Code, w.Body)
		}
	}
	// An agent's code too (MCP, #96).
	if w, out := agentPost(h, "/agent/sign-up", `{"email":"nieuw@voorbeeld.nl","accepted_terms":true,"agent":"Codex"}`); w.Code != http.StatusTooManyRequests || out["code"] != "mail.budget" {
		t.Errorf("agent sign-up: %d %s", w.Code, w.Body)
	}
	for _, table := range []string{"emails", "password_resets", "email_tokens", "pending_signups"} {
		if n := countRows(t, m, table); n != 0 {
			t.Errorf("%d rows in %s", n, table)
		}
	}
	if n := refusedToday(t, m.Store); n != len(calls)+1 {
		t.Errorf("%d refusals counted", n)
	}
}

// At three quarters, the open routes stop, the reset form included, and a
// signed-in account's link still goes out: here the admin's reset.
func TestMailBudgetKeepsAReserveForAccounts(t *testing.T) {
	_, m, _, adminCookie, user := adminApp(t)
	t.Setenv("APP_URL", "https://monitor.example/")
	h := AppHandler(m)
	fillMailBudget(t, m.Store, 3)
	if w := signedOutPost(h, "/api/code/start", `{"email":"niemand@voorbeeld.nl","accepted_terms":true}`, "localhost"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("code: %d %s", w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("reset form: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, adminCookie, "POST", "/api/admin/accounts/"+user+"/reset", `{}`); w.Code >= 300 {
		t.Fatalf("admin reset: %d %s", w.Code, w.Body)
	}
	if n := countRows(t, m, "emails"); n != 1 {
		t.Fatalf("%d emails", n)
	}
}

// While email is off, mail.off comes first and nothing is counted.
func TestMailOffBeforeTheMailBudget(t *testing.T) {
	h, m, _ := mailOffApp(t)
	fillMailBudget(t, m.Store, 4)
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != http.StatusServiceUnavailable || codeOf(w) != "mail.off" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := refusedToday(t, m.Store); n != 0 {
		t.Fatalf("%d refusals", n)
	}
}
