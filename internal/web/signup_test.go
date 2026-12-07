package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

// browser is one browser in a sign-up test: it keeps the cookies the app
// sets, like a real one, and sends them back.
type browser struct {
	h       http.Handler
	lang    string
	cookies map[string]string
}

func newBrowser(h http.Handler, lang string) *browser {
	return &browser{h: h, lang: lang, cookies: map[string]string{}}
}

func (b *browser) post(path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrfFor(b.cookies[sessionCookie]))
	if b.lang != "" {
		r.Header.Set("Accept-Language", b.lang)
	}
	for name, value := range b.cookies {
		if name != signupCookie || strings.HasPrefix(path, "/api/signup") {
			r.AddCookie(&http.Cookie{Name: name, Value: value})
		}
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return w
}

// signupEmails returns the subject and text of the emails queued for a
// sign-up to address, and of those to the account with it, oldest first.
func signupEmails(t *testing.T, m *monitor.Manager, address, kind string) []string {
	t.Helper()
	rows, err := m.Store.DB.Query(t.Context(), `SELECT subject || E'\n' || text_body FROM emails WHERE address = $1 AND kind = $2 AND failed_at IS NULL ORDER BY created_at, id`, address, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

var codePattern = regexp.MustCompile(`^(\d{6}) `)
var linkPattern = regexp.MustCompile(`/account-bevestigen#t=([0-9a-f]{64})|/en/confirm-account#t=([0-9a-f]{64})`)

// lastCode is the code and link token of the newest code email to address.
func lastCode(t *testing.T, m *monitor.Manager, address string) (code, link string) {
	t.Helper()
	emails := signupEmails(t, m, address, "signup_code")
	if len(emails) == 0 {
		t.Fatalf("no code email to %s", address)
	}
	last := emails[len(emails)-1]
	c := codePattern.FindStringSubmatch(last)
	if c == nil {
		t.Fatalf("no code in %q", last)
	}
	if l := linkPattern.FindStringSubmatch(last); l != nil {
		link = l[1] + l[2]
	}
	return c[1], link
}

// signUp makes a confirmed account the way a browser does: Account maken,
// then the code from the email. It returns the answer to the code.
func signUp(t *testing.T, m *monitor.Manager, b *browser, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	if w := b.post("/api/signup", `{"email":"`+email+`","password":"`+password+`"}`); w.Code != 202 {
		t.Fatalf("sign-up: %d %s", w.Code, w.Body)
	}
	code, _ := lastCode(t, m, email)
	return b.post("/api/signup/verify", `{"code":"`+code+`"}`)
}

func signupApp(t *testing.T) (http.Handler, *monitor.Manager) {
	t.Helper()
	m := testManager(t)
	t.Setenv("APP_URL", "https://monitor.example")
	saved := signupAnswerTime
	signupAnswerTime = 50 * time.Millisecond
	t.Cleanup(func() { signupAnswerTime = saved })
	return AppHandler(m), m
}

func usersWith(t *testing.T, m *monitor.Manager, email string) int {
	t.Helper()
	var n int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM users WHERE email = $1`, email).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func expire(t *testing.T, m *monitor.Manager, email string) {
	t.Helper()
	if _, err := m.Store.DB.Exec(t.Context(), `UPDATE pending_signups SET expires_at = now() - interval '1 second', last_sent_at = now() - interval '2 minutes' WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
}

// waitForResend moves the last send back, so Stuur opnieuw may go again.
func waitForResend(t *testing.T, m *monitor.Manager, email string) {
	t.Helper()
	if _, err := m.Store.DB.Exec(t.Context(), `UPDATE pending_signups SET last_sent_at = last_sent_at - interval '61 seconds' WHERE email = $1`, email); err != nil {
		t.Fatal(err)
	}
}

// The code from the email makes the account, signs this browser in, and hands
// back the product and the MCP answer from the landing page.
func TestSignupWithTheCode(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	w := b.post("/api/signup", `{"email":"nieuw@voorbeeld.nl","password":"long enough pw","prompt":"PS5 Slim tot 300","mcp":true}`)
	if w.Code != 202 || b.cookies[signupCookie] == "" || b.cookies[sessionCookie] != "" {
		t.Fatalf("%d %s %v", w.Code, w.Body, b.cookies)
	}
	if usersWith(t, m, "nieuw@voorbeeld.nl") != 0 {
		t.Fatal("the account exists before the code")
	}
	emails := signupEmails(t, m, "nieuw@voorbeeld.nl", "signup_code")
	if len(emails) != 1 || !strings.Contains(emails[0], " is je code voor Marktplaats Monitor") || !strings.Contains(emails[0], "https://monitor.example/account-bevestigen#t=") {
		t.Fatalf("%q", emails)
	}
	code, _ := lastCode(t, m, "nieuw@voorbeeld.nl")
	// Typed with the space from the email.
	w = b.post("/api/signup/verify", `{"code":"`+code[:3]+" "+code[3:]+`"}`)
	var view struct {
		Authenticated bool
		Account       store.Account
		Prompt        string
		MCP           bool
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || !view.Authenticated || view.Account.Email != "nieuw@voorbeeld.nl" || view.Prompt != "PS5 Slim tot 300" || !view.MCP {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b.cookies[sessionCookie] == "" || b.cookies[signupCookie] != "" {
		t.Fatalf("cookies after the code: %v", b.cookies)
	}
	if usersWith(t, m, "nieuw@voorbeeld.nl") != 1 {
		t.Fatal("no account after the code")
	}
	// The code works once: the cookie went with it.
	if got := b.post("/api/signup/verify", `{"code":"`+code+`"}`); got.Code != 410 {
		t.Fatalf("second use: %d %s", got.Code, got.Body)
	}
}

// A free and a taken address get the same answer, cookie and time; only the
// free one gets the code, and the owner of the taken one is told once a day.
func TestSignupDoesNotTellWhoHasAnAccount(t *testing.T) {
	h, m := signupApp(t)
	owner, err := m.Store.CreateAccount("bezet@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	answer := func(email string) (int, string, bool, time.Duration) {
		b := newBrowser(h, "nl")
		start := time.Now()
		w := b.post("/api/signup", `{"email":"`+email+`","password":"another password"}`)
		return w.Code, strings.ReplaceAll(w.Body.String(), email, "EMAIL"), b.cookies[signupCookie] != "", time.Since(start)
	}
	freeCode, freeBody, freeCookie, freeTime := answer("vrij@voorbeeld.nl")
	takenCode, takenBody, takenCookie, takenTime := answer("bezet@voorbeeld.nl")
	if freeCode != 202 || takenCode != freeCode || takenBody != freeBody || !freeCookie || !takenCookie {
		t.Fatalf("free %d %s %v, taken %d %s %v", freeCode, freeBody, freeCookie, takenCode, takenBody, takenCookie)
	}
	if diff := takenTime - freeTime; diff > 300*time.Millisecond || diff < -300*time.Millisecond {
		t.Errorf("free took %v, taken %v", freeTime, takenTime)
	}
	if n := len(signupEmails(t, m, "bezet@voorbeeld.nl", "signup_code")); n != 0 {
		t.Fatal("a taken address got a code")
	}
	exists := signupEmails(t, m, "bezet@voorbeeld.nl", "account_exists")
	if len(exists) != 1 || !strings.Contains(exists[0], "Je hebt al een account") || !strings.Contains(exists[0], "https://monitor.example/wachtwoord-vergeten") {
		t.Fatalf("%q", exists)
	}
	// Again today: no second email, the same answer.
	if code, body, _, _ := answer("bezet@voorbeeld.nl"); code != 202 || body != freeBody {
		t.Fatal(code, body)
	}
	if n := len(signupEmails(t, m, "bezet@voorbeeld.nl", "account_exists")); n != 1 {
		t.Fatalf("%d account_exists emails in a day", n)
	}
	// The taken one's tab can't confirm: every code is wrong, as for a typo.
	b := newBrowser(h, "nl")
	b.post("/api/signup", `{"email":"bezet@voorbeeld.nl","password":"another password"}`)
	waitForResend(t, m, "bezet@voorbeeld.nl")
	if w := b.post("/api/signup/verify", `{"code":"123456"}`); w.Code != 400 || codeOf(w) != "signup.code_wrong" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if usersWith(t, m, "bezet@voorbeeld.nl") != 1 {
		t.Fatal("a second account")
	}
	_ = owner
}

// The owner of a deleted account is told to sign in to restore it, and an
// admin to use the server for a new password.
func TestAccountExistsEmailVariants(t *testing.T) {
	h, m := signupApp(t)
	deleted, err := m.Store.CreateAccount("weg@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store.DB.Exec(t.Context(), `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted); err != nil {
		t.Fatal(err)
	}
	admin, err := m.Store.CreateAccount("baas@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store.DB.Exec(t.Context(), `UPDATE users SET role = 'admin' WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"weg@voorbeeld.nl", "baas@voorbeeld.nl"} {
		newBrowser(h, "nl").post("/api/signup", `{"email":"`+email+`","password":"another password"}`)
	}
	if got := signupEmails(t, m, "weg@voorbeeld.nl", "account_exists"); len(got) != 1 || !strings.Contains(got[0], "Je account is verwijderd. Log binnen 30 dagen na het verwijderen in om het te herstellen.") {
		t.Fatalf("%q", got)
	}
	if got := signupEmails(t, m, "baas@voorbeeld.nl", "account_exists"); len(got) != 1 || !strings.Contains(got[0], "reset-password") || strings.Contains(got[0], "wachtwoord-vergeten") {
		t.Fatalf("%q", got)
	}
}

// A wrong code says how many tries are left and counts as a failed sign-in;
// the fifth stops the code, and an hour old code has expired.
func TestSignupCodeTries(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	b.post("/api/signup", `{"email":"typo@voorbeeld.nl","password":"long enough pw"}`)
	code, _ := lastCode(t, m, "typo@voorbeeld.nl")
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for left := store.SignupTries - 1; left > 0; left-- {
		w := b.post("/api/signup/verify", `{"code":"`+wrong+`"}`)
		var body struct {
			Code      string
			TriesLeft int `json:"tries_left"`
		}
		if w.Code != 400 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != "signup.code_wrong" && body.Code != "signup.code_wrong_one" || body.TriesLeft != left {
			t.Fatalf("left %d: %d %s", left, w.Code, w.Body)
		}
		if _, err := m.Store.DB.Exec(t.Context(), `UPDATE login_attempts SET failures = 0`); err != nil {
			t.Fatal(err)
		}
	}
	if w := b.post("/api/signup/verify", `{"code":"`+wrong+`"}`); w.Code != 410 || codeOf(w) != "signup.code_used_up" {
		t.Fatalf("fifth: %d %s", w.Code, w.Body)
	}
	if w := b.post("/api/signup/verify", `{"code":"`+code+`"}`); w.Code != 410 || codeOf(w) != "signup.code_used_up" {
		t.Fatalf("right code after five wrong: %d %s", w.Code, w.Body)
	}
	// Stuur opnieuw makes a new code that works.
	waitForResend(t, m, "typo@voorbeeld.nl")
	if w := b.post("/api/signup/resend", "{}"); w.Code != 202 {
		t.Fatalf("resend: %d %s", w.Code, w.Body)
	}
	fresh, _ := lastCode(t, m, "typo@voorbeeld.nl")
	expire(t, m, "typo@voorbeeld.nl")
	if w := b.post("/api/signup/verify", `{"code":"`+fresh+`"}`); w.Code != 410 || codeOf(w) != "signup.code_expired" {
		t.Fatalf("expired: %d %s", w.Code, w.Body)
	}
}

// Wrong codes count with wrong passwords: enough of them lock the IP out.
func TestWrongCodesLockTheIPOut(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	for i := range loginAttempts {
		email := "raad" + string(rune('a'+i)) + "@voorbeeld.nl"
		b.post("/api/signup", `{"email":"`+email+`","password":"long enough pw"}`)
		if w := b.post("/api/signup/verify", `{"code":"999999x"}`); w.Code != 400 {
			t.Fatalf("try %d: %d %s", i, w.Code, w.Body)
		}
		if _, err := m.Store.DB.Exec(t.Context(), `UPDATE login_attempts SET signups = 0`); err != nil {
			t.Fatal(err)
		}
	}
	if w := b.post("/api/signup/verify", `{"code":"999999x"}`); w.Code != 429 {
		t.Fatalf("after %d wrong codes: %d %s", loginAttempts, w.Code, w.Body)
	}
}

// Stuur opnieuw waits a minute, sends at most three codes an hour (signing up
// again included), and the old code and link stop working.
func TestSignupResend(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	b.post("/api/signup", `{"email":"nog@voorbeeld.nl","password":"long enough pw"}`)
	oldCode, oldLink := lastCode(t, m, "nog@voorbeeld.nl")
	w := b.post("/api/signup/resend", "{}")
	if w.Code != 429 || codeOf(w) != "signup.resend_wait" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("at once: %d %s", w.Code, w.Body)
	}
	waitForResend(t, m, "nog@voorbeeld.nl")
	if w := b.post("/api/signup/resend", "{}"); w.Code != 202 || !strings.Contains(w.Body.String(), `"retry_after":60`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if n := len(signupEmails(t, m, "nog@voorbeeld.nl", "signup_code")); n != 1 {
		t.Fatalf("%d code emails waiting, want only the newest", n)
	}
	if w := b.post("/api/signup/verify", `{"code":"`+oldCode+`"}`); w.Code != 400 {
		t.Fatalf("old code: %d %s", w.Code, w.Body)
	}
	if w := newBrowser(h, "nl").post("/api/signup/link/check", `{"token":"`+oldLink+`"}`); w.Code != 410 {
		t.Fatalf("old link: %d %s", w.Code, w.Body)
	}
	// Signing up again counts as the third code; then the hour is full.
	waitForResend(t, m, "nog@voorbeeld.nl")
	if w := b.post("/api/signup", `{"email":"nog@voorbeeld.nl","password":"long enough pw"}`); w.Code != 202 {
		t.Fatalf("third: %d %s", w.Code, w.Body)
	}
	waitForResend(t, m, "nog@voorbeeld.nl")
	if w := b.post("/api/signup/resend", "{}"); w.Code != 429 || codeOf(w) != "signup.email_limit" {
		t.Fatalf("fourth: %d %s", w.Code, w.Body)
	}
	if w := b.post("/api/signup", `{"email":"nog@voorbeeld.nl","password":"long enough pw"}`); w.Code != 429 || codeOf(w) != "signup.email_limit" {
		t.Fatalf("fourth by signing up again: %d %s", w.Code, w.Body)
	}
}

// Another sign-up for the address replaces the pending one: the old tab's
// cookie stops working.
func TestSigningUpAgainReplacesThePendingOne(t *testing.T) {
	h, m := signupApp(t)
	first, second := newBrowser(h, "nl"), newBrowser(h, "nl")
	first.post("/api/signup", `{"email":"twee@voorbeeld.nl","password":"first password"}`)
	code, _ := lastCode(t, m, "twee@voorbeeld.nl")
	waitForResend(t, m, "twee@voorbeeld.nl")
	second.post("/api/signup", `{"email":"twee@voorbeeld.nl","password":"second password"}`)
	if w := first.post("/api/signup/verify", `{"code":"`+code+`"}`); w.Code != 410 || codeOf(w) != "signup.gone" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	fresh, _ := lastCode(t, m, "twee@voorbeeld.nl")
	if w := second.post("/api/signup/verify", `{"code":"`+fresh+`"}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The account has the second password.
	if _, ok := m.Store.CheckAccount("twee@voorbeeld.nl", "second password"); !ok {
		t.Fatal("not the second password")
	}
}

// The link: in the browser that signed up, one click; in another browser it
// needs the password chosen at sign-up, and a wrong one counts as an attempt.
// After that the first tab's code answers that the sign-up is done.
func TestSignupWithTheLink(t *testing.T) {
	h, m := signupApp(t)
	here := newBrowser(h, "nl")
	here.post("/api/signup", `{"email":"link@voorbeeld.nl","password":"long enough pw","prompt":"iPhone 15"}`)
	code, link := lastCode(t, m, "link@voorbeeld.nl")
	if link == "" {
		t.Fatal("no link in the email")
	}
	w := here.post("/api/signup/link/check", `{"token":"`+link+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"same_browser":true`) || !strings.Contains(w.Body.String(), `"email":"link@voorbeeld.nl"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	phone := newBrowser(h, "nl")
	if w := phone.post("/api/signup/link/check", `{"token":"`+link+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"same_browser":false`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := phone.post("/api/signup/link/confirm", `{"token":"`+link+`","password":"not the one"}`); w.Code != 403 || codeOf(w) != "signup.wrong_password" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var failures int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT failures FROM login_attempts WHERE ip = '192.0.2.1'`).Scan(&failures); err != nil || failures != 1 {
		t.Fatalf("a wrong password on the link page counts as an attempt: %d %v", failures, err)
	}
	w = phone.post("/api/signup/link/confirm", `{"token":"`+link+`","password":"long enough pw"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"prompt":"iPhone 15"`) || phone.cookies[sessionCookie] == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// It works once, and the first tab hears it was used elsewhere.
	if w := phone.post("/api/signup/link/check", `{"token":"`+link+`"}`); w.Code != 410 || codeOf(w) != "signup.link_invalid" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := here.post("/api/signup/verify", `{"code":"`+code+`"}`); w.Code != 410 || codeOf(w) != "signup.done" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// In the browser that signed up, the link needs no password.
func TestSignupLinkInTheSameBrowser(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "en")
	b.post("/api/signup", `{"email":"same@example.com","password":"long enough pw"}`)
	emails := signupEmails(t, m, "same@example.com", "signup_code")
	if len(emails) != 1 || !strings.Contains(emails[0], "is your Marktplaats Monitor code") || !strings.Contains(emails[0], "https://monitor.example/en/confirm-account#t=") {
		t.Fatalf("%q", emails)
	}
	_, link := lastCode(t, m, "same@example.com")
	if w := b.post("/api/signup/link/confirm", `{"token":"`+link+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"language":"en"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Before the code, there's no account: signing in answers like a wrong
// password.
func TestSigningInBeforeConfirmingIsAWrongPassword(t *testing.T) {
	h, _ := signupApp(t)
	b := newBrowser(h, "nl")
	b.post("/api/signup", `{"email":"wacht@voorbeeld.nl","password":"long enough pw"}`)
	if w := b.post("/api/login", `{"username":"wacht@voorbeeld.nl","password":"long enough pw"}`); w.Code != 401 || codeOf(w) != "web.signin_incorrect" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// An address that got an account between Account maken and the code (by an
// email change, #17) answers 409: the code proved the inbox.
func TestAddressTakenBeforeConfirming(t *testing.T) {
	h, m := signupApp(t)
	b := newBrowser(h, "nl")
	b.post("/api/signup", `{"email":"race@voorbeeld.nl","password":"long enough pw"}`)
	code, _ := lastCode(t, m, "race@voorbeeld.nl")
	if _, err := m.Store.CreateAccount("race@voorbeeld.nl", "someone else 123", i18n.NL); err != nil {
		t.Fatal(err)
	}
	if w := b.post("/api/signup/verify", `{"code":"`+code+`"}`); w.Code != 409 || codeOf(w) != "account.exists" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The form's checks come before anything is made, as before.
func TestSignupFormChecks(t *testing.T) {
	h, m := signupApp(t)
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
	if b.cookies[signupCookie] != "" {
		t.Fatal("a refused form set the cookie")
	}
	// Without the cookie, the code and resend routes have nothing to work on.
	if w := b.post("/api/signup/verify", `{"code":"123456"}`); w.Code != 410 || codeOf(w) != "signup.gone" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := b.post("/api/signup/resend", "{}"); w.Code != 410 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	_ = m
}
