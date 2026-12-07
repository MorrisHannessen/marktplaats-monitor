package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/monitor"
)

// as sends a POST (or GET without a body) with this session cookie and its
// CSRF token, and returns the answer and the session cookie it set, if any.
func as(h http.Handler, cookie, method, path, body string) (*httptest.ResponseRecorder, string) {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrfFor(cookie))
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			return w, c.Value
		}
	}
	return w, ""
}

func signedInAs(t *testing.T, h http.Handler, cookie string) bool {
	t.Helper()
	w, _ := as(h, cookie, "GET", "/api/session", "")
	return strings.Contains(w.Body.String(), `"authenticated":true`)
}

func codeOf(w *httptest.ResponseRecorder) string {
	var body struct{ Code string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return body.Code
}

// lastToken is the token in the newest email to address.
func lastToken(t *testing.T, m *monitor.Manager, address string) string {
	t.Helper()
	var text string
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT text_body FROM emails WHERE address = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, address).Scan(&text); err != nil {
		t.Fatal(err)
	}
	match := resetToken.FindStringSubmatch(text)
	if match == nil {
		t.Fatalf("no link in %q", text)
	}
	return match[1]
}

func TestChangePasswordOnTheAccountPage(t *testing.T) {
	h, m, user := resetApp(t)
	cookie, other := sessionFor(t, m.Store, user), sessionFor(t, m.Store, user)
	if w, _ := as(h, cookie, "POST", "/api/account/password", `{"current":"old password 123","password":"old password 123"}`); w.Code != 400 || codeOf(w) != "account.password_rule" {
		t.Fatalf("the same password: %d %s", w.Code, w.Body)
	}
	w, fresh := as(h, cookie, "POST", "/api/account/password", `{"current":"old password 123","password":"new password 456"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"other_sessions":0`) || fresh == "" || fresh == cookie {
		t.Fatalf("change: %d %s, new cookie %q", w.Code, w.Body, fresh)
	}
	if signedInAs(t, h, cookie) || signedInAs(t, h, other) || !signedInAs(t, h, fresh) {
		t.Fatal("want only the new cookie to work")
	}
	// Wrong passwords count like sign-in: the sixth try in a row is locked out.
	for i := range loginAttempts {
		if w, _ := as(h, fresh, "POST", "/api/account/password", `{"current":"wrong password 0","password":"other password 789"}`); w.Code != 403 || codeOf(w) != "account.wrong_password" {
			t.Fatalf("wrong password %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if w, _ := as(h, fresh, "POST", "/api/account/password", `{"current":"new password 456","password":"other password 789"}`); w.Code != 429 {
		t.Fatalf("after %d wrong passwords: %d, want 429", loginAttempts, w.Code)
	}
}

func TestSignOutEverywhereKeepsThisBrowser(t *testing.T) {
	h, m, user := resetApp(t)
	cookie, other := sessionFor(t, m.Store, user), sessionFor(t, m.Store, user)
	w, _ := as(h, cookie, "GET", "/api/account", "")
	if !strings.Contains(w.Body.String(), `"other_sessions":1`) || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) {
		t.Fatalf("account: %s", w.Body)
	}
	w, fresh := as(h, cookie, "POST", "/api/account/sessions/end-others", `{}`)
	if w.Code != 200 || fresh == "" || signedInAs(t, h, other) || signedInAs(t, h, cookie) || !signedInAs(t, h, fresh) {
		t.Fatalf("end others: %d %s", w.Code, w.Body)
	}
}

func TestChangeEmailThroughTheLinks(t *testing.T) {
	h, m, user := resetApp(t)
	if _, err := m.Store.CreateAccount("bezet@voorbeeld.nl", "old password 123", "nl"); err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	// A taken address gets the same 202: the form doesn't tell who has an account.
	for _, address := range []string{"bezet@voorbeeld.nl", "nieuw@voorbeeld.nl"} {
		if w, _ := as(h, cookie, "POST", "/api/account/email", `{"email":"`+address+`","password":"old password 123"}`); w.Code != 202 || !strings.Contains(w.Body.String(), `"pending_email":{"email":"`+address+`"`) {
			t.Fatalf("%s: %d %s", address, w.Code, w.Body)
		}
	}
	token := lastToken(t, m, "nieuw@voorbeeld.nl")
	if w, _ := as(h, "", "POST", "/api/email-change/check", `{"token":"`+token+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"from":"ik@voorbeeld.nl","to":"nieuw@voorbeeld.nl"`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, "", "POST", "/api/email-change/confirm", `{"token":"`+token+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"nieuw@voorbeeld.nl"`) {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	if !signedInAs(t, h, cookie) {
		t.Fatal("confirming ended the session")
	}
	if w, _ := as(h, "", "POST", "/api/email-change/confirm", `{"token":"`+token+`"}`); w.Code != 410 || codeOf(w) != "account.email_link_invalid" {
		t.Fatalf("a used link: %d %s", w.Code, w.Body)
	}
	undo := lastToken(t, m, "ik@voorbeeld.nl")
	if w, _ := as(h, "", "POST", "/api/email-change/undo/check", `{"token":"`+undo+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"from":"nieuw@voorbeeld.nl","to":"ik@voorbeeld.nl"`) {
		t.Fatalf("undo check: %d %s", w.Code, w.Body)
	}
	w, _ := as(h, "", "POST", "/api/email-change/undo", `{"token":"`+undo+`"}`)
	var answer struct {
		ResetToken string `json:"reset_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &answer)
	if w.Code != 200 || answer.ResetToken == "" || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) || signedInAs(t, h, cookie) {
		t.Fatalf("undo: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, "", "POST", "/api/password-reset/check", `{"token":"`+answer.ResetToken+`"}`); w.Code != 200 {
		t.Fatalf("the undo's reset link: %d %s", w.Code, w.Body)
	}
}

func TestDeleteAndRestoreBySigningIn(t *testing.T) {
	h, m, user := resetApp(t)
	cookie := sessionFor(t, m.Store, user)
	if w, _ := as(h, cookie, "POST", "/api/account/delete", `{"password":"wrong password 0"}`); w.Code != 403 || codeOf(w) != "account.wrong_password" {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body)
	}
	w, cleared := as(h, cookie, "POST", "/api/account/delete", `{"password":"old password 123"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) || cleared != "" || signedInAs(t, h, cookie) {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	// A wrong password gets what any wrong password gets; the right one learns
	// the account is deleted, and gets no session until it restores.
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"wrong password 0"}`); w.Code != 401 {
		t.Fatalf("wrong password, deleted account: %d", w.Code)
	}
	w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`)
	if w.Code != 409 || codeOf(w) != "account.deleted" || !strings.Contains(w.Body.String(), `"deleted_at":"`) || session != "" {
		t.Fatalf("sign-in without restore: %d %s %q", w.Code, w.Body, session)
	}
	w, session = as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123","restore":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"restored":{`) || session == "" || !signedInAs(t, h, session) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
}

// An admin can't delete their account on the page, whatever the password.
func TestAdminCannotDeleteOnThePage(t *testing.T) {
	m := testManager(t)
	admin := testAdmin(t, m.Store)
	cookie := sessionFor(t, m.Store, admin.ID)
	if w, _ := as(AppHandler(m), cookie, "POST", "/api/account/delete", `{"password":"anything at all"}`); w.Code != 403 || codeOf(w) != "account.admin_on_server" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Without APP_URL a link can't work, so the email change says it doesn't work
// now, before it asks for the password.
func TestEmailChangeNeedsTheSiteAddress(t *testing.T) {
	m := testManager(t)
	t.Setenv("APP_URL", "")
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	if w, _ := as(AppHandler(m), cookie, "POST", "/api/account/email", `{"email":"nieuw@voorbeeld.nl","password":"old password 123"}`); w.Code != 503 || codeOf(w) != "account.email_change_unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
