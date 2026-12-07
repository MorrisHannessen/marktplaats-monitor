package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// mailOffApp is resetApp with email switched off (MAIL_ENABLED=false): a site
// address, short answer times (also for a sign-up with email on) and a normal
// account ik@voorbeeld.nl with password "old password 123".
func mailOffApp(t *testing.T) (http.Handler, *monitor.Manager, string) {
	t.Helper()
	_, m, user := resetApp(t)
	saved := signupAnswerTime
	signupAnswerTime = 50 * time.Millisecond
	t.Cleanup(func() { signupAnswerTime = saved })
	m.Store.MailOff = true
	return AppHandler(m), m, user
}

func countRows(t *testing.T, m *monitor.Manager, table string) int {
	t.Helper()
	var n int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// sessionMail is the mail field of GET /api/session, signed in with cookie
// or not ("").
func sessionMail(t *testing.T, h http.Handler, cookie string) (mail, authenticated bool) {
	t.Helper()
	w, _ := as(h, cookie, "GET", "/api/session", "")
	var view struct {
		Mail          *bool
		Authenticated bool
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); w.Code != 200 || err != nil || view.Mail == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return *view.Mail, view.Authenticated
}

// Every session answer says whether email is on, signed in or not.
func TestSessionSaysWhetherMailIsOn(t *testing.T) {
	_, m, user := resetApp(t)
	cookie := sessionFor(t, m.Store, user)
	for _, off := range []bool{false, true} {
		m.Store.MailOff = off
		h := AppHandler(m)
		if mail, in := sessionMail(t, h, ""); mail == off || in {
			t.Errorf("email off %v, signed out: mail %v", off, mail)
		}
		if mail, in := sessionMail(t, h, cookie); mail == off || !in {
			t.Errorf("email off %v, signed in: mail %v, signed in %v", off, mail, in)
		}
	}
}

// While email is off, Account maken makes the account at once and signs this
// browser in, with the answer a confirmed code gets: the app carries on as
// after a confirmation.
func TestSignupWithMailOff(t *testing.T) {
	h, m, _ := mailOffApp(t)
	// A sign-up waiting for its code since email was on.
	m.Store.MailOff = false
	if w := newBrowser(h, "nl").post("/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"another password"}`); w.Code != 202 {
		t.Fatalf("with email on: %d %s", w.Code, w.Body)
	}
	m.Store.MailOff = true
	b := newBrowser(h, "en")
	b.cookies[signupCookie] = strings.Repeat("a", 64)
	w := b.post("/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"long enough pw","prompt":"PS5 Slim tot 300","mcp":true}`)
	var view struct {
		Required, Authenticated, Mail bool
		Account                       store.Account
		Prompt                        string
		MCP                           bool
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || !view.Required || !view.Authenticated || view.Mail ||
		view.Account.Email != "nieuw@voorbeeld.nl" || view.Account.Role != store.RoleUser || view.Account.Language != "en" ||
		view.Prompt != "PS5 Slim tot 300" || !view.MCP {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b.cookies[sessionCookie] == "" || b.cookies[signupCookie] != "" || w.Header().Get("X-CSRF-Token") != csrfFor(b.cookies[sessionCookie]) {
		t.Fatalf("cookies %v, CSRF %q", b.cookies, w.Header().Get("X-CSRF-Token"))
	}
	// The session cookie a sign-in sets: a new token, out of reach of scripts.
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && (!c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != int(sessionLifetime/time.Second) || len(c.Value) != 64) {
			t.Fatalf("session cookie %+v", c)
		}
	}
	if !signedInAs(t, h, b.cookies[sessionCookie]) {
		t.Fatal("the session doesn't work")
	}
	if usersWith(t, m, "nieuw@voorbeeld.nl") != 1 {
		t.Fatal("no account")
	}
	var signedInAt int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = 'nieuw@voorbeeld.nl' AND last_sign_in_at IS NOT NULL`).Scan(&signedInAt); err != nil || signedInAt != 1 {
		t.Fatalf("last sign-in: %d %v", signedInAt, err)
	}
	// The waiting sign-up went, and its code email with it.
	if n := countRows(t, m, "pending_signups"); n != 0 {
		t.Fatalf("%d sign-ups still wait", n)
	}
	if n := countRows(t, m, "emails"); n != 0 {
		t.Fatalf("%d emails", n)
	}
	// It signs in with that password, like any account.
	if w, cookie := as(h, "", "POST", "/api/login", `{"username":"nieuw@voorbeeld.nl","password":"long enough pw"}`); w.Code != 200 || cookie == "" {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body)
	}
}

// A taken address is told so, the same way whatever its account's state or
// role, and the form's checks come first, as with email on.
func TestSignupWithMailOffChecks(t *testing.T) {
	h, m, user := mailOffApp(t)
	blocked, err := m.Store.CreateAccount("geblokkeerd@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := m.Store.CreateAccount("verwijderd@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := m.Store.CreateAccount("beheer@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET blocked_at = now() WHERE id = $1`, blocked)
	execSQL(t, m.Store, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted)
	execSQL(t, m.Store, `UPDATE users SET role = 'admin' WHERE id = $1`, admin)
	var bodies []string
	for _, email := range []string{"ik@voorbeeld.nl", "IK@voorbeeld.nl", "geblokkeerd@voorbeeld.nl", "verwijderd@voorbeeld.nl", "beheer@voorbeeld.nl"} {
		b := newBrowser(h, "nl")
		w := b.post("/api/signup", `{"email":"`+email+`","password":"long enough pw"}`)
		if w.Code != http.StatusConflict || codeOf(w) != "account.exists" || b.cookies[sessionCookie] != "" {
			t.Fatalf("%s: %d %s %v", email, w.Code, w.Body, b.cookies)
		}
		bodies = append(bodies, w.Body.String())
	}
	for _, body := range bodies[1:] {
		if body != bodies[0] {
			t.Fatalf("a blocked, deleted or admin account answers differently: %q", bodies)
		}
	}
	if id, ok := m.Store.CheckAccount("ik@voorbeeld.nl", "old password 123"); !ok || id != user {
		t.Fatal("signing up again changed the account")
	}
	b := newBrowser(h, "nl")
	for body, want := range map[string]string{
		`{"email":"geen-adres","password":"long enough pw"}`:  "account.email_invalid",
		`{"email":"kort@voorbeeld.nl","password":"short"}`:    "account.password_short",
		`{"email":"x\"<a@b.nl>","password":"long enough pw"}`: "account.email_invalid",
	} {
		if w := b.post("/api/signup", body); w.Code != 400 || codeOf(w) != want {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if b.cookies[sessionCookie] != "" || usersWith(t, m, "kort@voorbeeld.nl") != 0 {
		t.Fatal("a refused form made an account")
	}
}

// Five new accounts an hour per IP, as with email on.
func TestSignupWithMailOffIsLimited(t *testing.T) {
	h, _, _ := mailOffApp(t)
	for i := range signupsPerHour + 1 {
		w := newBrowser(h, "nl").post("/api/signup", fmt.Sprintf(`{"email":"user%d@example.com","password":"long enough password"}`, i))
		want := 200
		if i == signupsPerHour {
			want = 429
		}
		if w.Code != want || want == 429 && codeOf(w) != "web.signup_limit" {
			t.Fatalf("sign-up %d: %d %s", i, w.Code, w.Body)
		}
	}
}

// A taken address costs a sign-up too: the 409 that tells it is taken counts
// toward the IP's limit, so sign-up can't test many addresses.
func TestSignupWithMailOffCountsTakenAddresses(t *testing.T) {
	h, _, _ := mailOffApp(t)
	for i := range signupsPerHour {
		if w := newBrowser(h, "nl").post("/api/signup", `{"email":"ik@voorbeeld.nl","password":"long enough pw"}`); w.Code != http.StatusConflict {
			t.Fatalf("try %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := newBrowser(h, "nl").post("/api/signup", `{"email":"vrij@voorbeeld.nl","password":"long enough pw"}`); w.Code != 429 || codeOf(w) != "web.signup_limit" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A sign-up that waited for its code since email was on can't take the
// account made while email was off, also once email is on again: its code, in
// the browser that started it, and its link, with the password chosen then, no
// longer work, and that password doesn't sign in.
func TestOldSignupDoesNotTakeAnAccountMadeWithMailOff(t *testing.T) {
	h, m, _ := mailOffApp(t)
	m.Store.MailOff = false
	other := newBrowser(h, "nl")
	if w := other.post("/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"someone elses pw"}`); w.Code != 202 {
		t.Fatalf("with email on: %d %s", w.Code, w.Body)
	}
	code, link := lastCode(t, m, "nieuw@voorbeeld.nl")
	if link == "" {
		t.Fatal("no link in the code email")
	}
	m.Store.MailOff = true
	if w := newBrowser(h, "nl").post("/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"long enough pw"}`); w.Code != 200 {
		t.Fatalf("with email off: %d %s", w.Code, w.Body)
	}
	m.Store.MailOff = false
	if w := other.post("/api/signup/verify", `{"code":"`+code+`"}`); w.Code != http.StatusGone || other.cookies[sessionCookie] != "" {
		t.Errorf("the old code: %d %s", w.Code, w.Body)
	}
	if w := newBrowser(h, "nl").post("/api/signup/link/confirm", `{"token":"`+link+`","password":"someone elses pw"}`); w.Code != http.StatusGone || codeOf(w) != "signup.link_invalid" {
		t.Errorf("the old link: %d %s", w.Code, w.Body)
	}
	if _, ok := m.Store.CheckAccount("nieuw@voorbeeld.nl", "someone elses pw"); ok {
		t.Error("the old sign-up's password signs in")
	}
	if _, ok := m.Store.CheckAccount("nieuw@voorbeeld.nl", "long enough pw"); !ok {
		t.Error("the account lost its password")
	}
}

// What needs an email answers 503 mail.off before it checks anything, so it
// counts no password and makes no link.
func TestMailOffRefusesWhatNeedsAnEmail(t *testing.T) {
	_, m, _, adminCookie, user := adminApp(t)
	m.Store.MailOff = true
	h := AppHandler(m)
	cookie := sessionFor(t, m.Store, user)
	for _, call := range []struct{ cookie, path, body string }{
		{"", "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`},
		{"", "/api/signup/verify", `{"code":"123456"}`},
		{"", "/api/signup/resend", `{}`},
		{"", "/api/signup/link/check", `{"token":"` + strings.Repeat("ab", 32) + `"}`},
		{"", "/api/signup/link/confirm", `{"token":"` + strings.Repeat("ab", 32) + `","password":"long enough pw"}`},
		{cookie, "/api/account/email", `{"email":"nieuw@voorbeeld.nl","password":"wrong password 0"}`},
		{cookie, "/api/account/email/resend", `{}`},
		{adminCookie, "/api/admin/accounts/" + user + "/reset", `{}`},
		{"", "/api/contact", `{"email":"ik@voorbeeld.nl","message":"Een goede vraag.","website":""}`},
	} {
		w, _ := as(h, call.cookie, "POST", call.path, call.body)
		if w.Code != http.StatusServiceUnavailable || codeOf(w) != "mail.off" || !strings.Contains(w.Body.String(), "E-mail staat nog uit, dus we kunnen nu geen mail sturen.") {
			t.Errorf("%s: %d %s", call.path, w.Code, w.Body)
		}
	}
	if w := requestIn(h, "en", "POST", "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, csrfFor("")); w.Code != 503 {
		t.Fatalf("%d %s", w.Code, w.Body)
	} else if text, _ := errorBody(t, w); text != "Email is still switched off, so we can't send email right now." {
		t.Errorf("English: %q", text)
	}
	// The wrong password above wasn't counted, and nothing was made.
	var failures int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT coalesce(sum(failures), 0) FROM login_attempts`).Scan(&failures); err != nil || failures != 0 {
		t.Errorf("sign-in attempts counted: %d %v", failures, err)
	}
	for _, table := range []string{"emails", "password_resets", "email_tokens", "pending_signups"} {
		if n := countRows(t, m, table); n != 0 {
			t.Errorf("%d rows in %s", n, table)
		}
	}
}

// While email is off, the links that exist keep working, and the actions that
// only email what happened go ahead without the email: a reset, a password
// change, cancelling a new address, a delete by the owner and by an admin, and
// a restore.
func TestMailOffKeepsWhatNeedsNoEmail(t *testing.T) {
	h, m, _, adminCookie, user := adminApp(t)
	other, err := m.Store.CreateAccount("ander@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	// With email on: a new address waits, and a reset link is sent.
	if w, _ := as(h, cookie, "POST", "/api/account/email", `{"email":"nieuw@voorbeeld.nl","password":"old password 123"}`); w.Code != 202 {
		t.Fatalf("email change: %d %s", w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != 202 {
		t.Fatalf("reset form: %d %s", w.Code, w.Body)
	}
	token := lastToken(t, m, "ik@voorbeeld.nl")
	execSQL(t, m.Store, `DELETE FROM emails`)

	m.Store.MailOff = true
	h = AppHandler(m)
	if w, _ := as(h, cookie, "POST", "/api/account/email/cancel", `{}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"pending_email":null`) {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/password-reset/check", `{"token":"`+token+`"}`, "localhost"); w.Code != 200 {
		t.Fatalf("check the link: %d %s", w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/password-reset/confirm", `{"token":"`+token+`","password":"new password 456"}`, "localhost"); w.Code != 200 {
		t.Fatalf("use the link: %d %s", w.Code, w.Body)
	}
	w, cookie := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"new password 456"}`)
	if w.Code != 200 || cookie == "" {
		t.Fatalf("sign in with the new password: %d %s", w.Code, w.Body)
	}
	w, next := as(h, cookie, "POST", "/api/account/password", `{"current":"new password 456","password":"third password 789"}`)
	if w.Code != 200 || next == "" {
		t.Fatalf("change the password: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, next, "POST", "/api/account/delete", `{"password":"third password 789"}`); w.Code != 200 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"third password 789","restore":true}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"restored":{`) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if deletedMS := adminPost(t, h, adminCookie, other, "delete", `{"password":"`+adminPassword+`"}`).DeletedMS; deletedMS == nil {
		t.Fatal("the admin's delete didn't happen")
	}
	if n := countRows(t, m, "emails"); n != 0 {
		t.Fatalf("%d emails queued while email is off: %q", n, emailTexts(t, m, user))
	}
}
