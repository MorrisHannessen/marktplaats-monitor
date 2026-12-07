package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

const adminPassword = "admin password 123"

// adminApp is the app with a site address, an admin beheer@voorbeeld.nl who
// knows their password, signed in with cookie, and a normal account
// ik@voorbeeld.nl with password "old password 123".
func adminApp(t *testing.T) (h http.Handler, m *monitor.Manager, admin, cookie, user string) {
	t.Helper()
	h, m, user = resetApp(t)
	admin, err := m.Store.CreateAccount("beheer@voorbeeld.nl", adminPassword, i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	buyerAdmin(t, m.Store, admin)
	return h, m, admin, sessionFor(t, m.Store, admin), user
}

// adminAccountJSON is the account in an answer of the admin page.
type adminAccountJSON struct {
	ID           string  `json:"id"`
	Email        string  `json:"email"`
	Role         string  `json:"role"`
	Language     string  `json:"language"`
	You          bool    `json:"you"`
	CreatedMS    int64   `json:"created_ms"`
	LastSignInMS *int64  `json:"last_sign_in_ms"`
	Products     int64   `json:"products"`
	Active       int64   `json:"active_products"`
	Sessions     int64   `json:"sessions"`
	BlockedMS    *int64  `json:"blocked_ms"`
	DeletedMS    *int64  `json:"deleted_ms"`
	PendingEmail *string `json:"pending_email"`
}

// adminPost sends an action and returns the account in its answer.
func adminPost(t *testing.T, h http.Handler, cookie, user, action, body string) adminAccountJSON {
	t.Helper()
	w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/"+action, body)
	var out struct{ Account adminAccountJSON }
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != 200 || err != nil || out.Account.ID != user {
		t.Fatalf("%s: %d %s (%v)", action, w.Code, w.Body, err)
	}
	return out.Account
}

func TestAdminRoutesAreForAdminsOnly(t *testing.T) {
	h, m, _, _, user := adminApp(t)
	normal := sessionFor(t, m.Store, user)
	routes := []string{"GET /api/admin/accounts", "GET /api/admin/scrapers", "GET /api/admin/deal-rules", "POST /api/admin/deal-rules/try", "PUT /api/admin/deal-rules",
		"GET /api/account/buyer", "PUT /api/account/buyer"}
	// A product's Koopregels, also the normal account's own product.
	own, err := m.Store.CreateWatch(t.Context(), m.Store.Queries, manualTestConfig(), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{own, "0192f3a4-0000-7000-8000-000000000009", "not-an-id"} {
		routes = append(routes, "GET /api/watches/"+id+"/buy-rules", "PUT /api/watches/"+id+"/buy-rules")
	}
	for _, action := range []string{"sign-out", "reset", "block", "unblock", "delete"} {
		// An account that exists answers like one that doesn't, or a bad ID:
		// a non-admin can't probe for accounts.
		for _, id := range []string{user, "0192f3a4-0000-7000-8000-000000000009", "not-an-id"} {
			routes = append(routes, "POST /api/admin/accounts/"+id+"/"+action)
		}
	}
	for _, route := range routes {
		method, path, _ := strings.Cut(route, " ")
		body := ""
		if method == "POST" {
			body = `{}`
		}
		if w, _ := as(h, "", method, path, body); w.Code != 401 || codeOf(w) != "web.signin_required" {
			t.Errorf("%s signed out: %d %s", route, w.Code, w.Body)
		}
		if w, _ := as(h, normal, method, path, body); w.Code != 403 || codeOf(w) != "web.admin_only" {
			t.Errorf("%s as a normal account: %d %s", route, w.Code, w.Body)
		}
	}
	if !signedInAs(t, h, normal) {
		t.Error("a refused request ended the session")
	}
}

func TestAdminAccountsList(t *testing.T) {
	h, m, admin, cookie, user := adminApp(t)
	password, err := store.HashNewPassword("long enough pw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store.StartSignup(t.Context(), store.SignupStart{Email: "wacht@voorbeeld.nl", Password: password, Lang: i18n.NL}, "https://monitor.example", time.Now()); err != nil {
		t.Fatal(err)
	}
	w, _ := as(h, cookie, "GET", "/api/admin/accounts", "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The exact keys the page reads.
	var raw struct {
		Accounts       []map[string]any `json:"accounts"`
		PendingSignups []map[string]any `json:"pending_signups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"active_products", "blocked_ms", "created_ms", "deleted_ms", "email", "id", "language", "last_sign_in_ms", "pending_email", "products", "role", "sessions", "you"}
	for _, account := range raw.Accounts {
		if keys := slices.Sorted(maps.Keys(account)); !slices.Equal(keys, wantKeys) {
			t.Fatalf("account keys %v, want %v", keys, wantKeys)
		}
	}
	if len(raw.PendingSignups) != 1 || raw.PendingSignups[0]["email"] != "wacht@voorbeeld.nl" {
		t.Fatalf("pending sign-ups %v", raw.PendingSignups)
	}
	if keys := slices.Sorted(maps.Keys(raw.PendingSignups[0])); !slices.Equal(keys, []string{"email", "expires_ms", "started_ms"}) {
		t.Fatalf("sign-up keys %v", keys)
	}
	var list struct{ Accounts []adminAccountJSON }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	// The admin, the account of resetApp and the tests' admin, newest first.
	if len(list.Accounts) != 3 || list.Accounts[0].ID != admin || list.Accounts[1].ID != user {
		t.Fatalf("accounts %+v", list.Accounts)
	}
	me, ik, other := list.Accounts[0], list.Accounts[1], list.Accounts[2]
	if !me.You || me.Role != "admin" || me.Sessions != 1 || ik.You || ik.Role != "user" || ik.Language != "nl" || ik.LastSignInMS != nil || ik.BlockedMS != nil || ik.DeletedMS != nil || ik.PendingEmail != nil {
		t.Errorf("me %+v, ik %+v", me, ik)
	}
	if other.Email != testkit.AdminEmail || other.Products != 1 || other.Active != 0 {
		t.Errorf("the tests' admin %+v, want its paused product", other)
	}
	// Signing in with the password notes it.
	before := time.Now().UnixMilli()
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`); w.Code != 200 {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body)
	}
	w, _ = as(h, cookie, "GET", "/api/admin/accounts", "")
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if got := list.Accounts[1].LastSignInMS; got == nil || *got < before-1 || list.Accounts[1].Sessions != 1 {
		t.Errorf("after signing in: %+v", list.Accounts[1])
	}
}

func TestAdminSignOutResetBlockAndUnblock(t *testing.T) {
	h, m, _, cookie, user := adminApp(t)
	session := sessionFor(t, m.Store, user)
	if got := adminPost(t, h, cookie, user, "sign-out", `{}`); got.Sessions != 0 || got.Email != "ik@voorbeeld.nl" {
		t.Errorf("after sign-out %+v", got)
	}
	if signedInAs(t, h, session) {
		t.Error("the account is still signed in")
	}
	adminPost(t, h, cookie, user, "reset", `{}`)
	texts := emailTexts(t, m, user)
	if len(texts) != 1 || !strings.Contains(texts[0], "https://monitor.example/nieuw-wachtwoord#t=") {
		t.Fatalf("emails %q, want the form's reset email", texts)
	}
	reset := resetToken.FindStringSubmatch(texts[0])[1]

	got := adminPost(t, h, cookie, user, "block", `{}`)
	if got.BlockedMS == nil {
		t.Fatalf("after block %+v", got)
	}
	// The right password learns the account is blocked; a wrong one doesn't.
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"wrong password 0"}`); w.Code != 401 || codeOf(w) != "web.signin_incorrect" {
		t.Errorf("wrong password, blocked account: %d %s", w.Code, w.Body)
	}
	w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`)
	if w.Code != 403 || codeOf(w) != "account.blocked" || session != "" || !strings.Contains(w.Body.String(), "Dit account is geblokkeerd.") {
		t.Errorf("right password, blocked account: %d %s %q", w.Code, w.Body, session)
	}
	if w := requestIn(h, "en", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`, csrfFor("")); !strings.Contains(w.Body.String(), "This account is blocked.") {
		t.Errorf("in English: %s", w.Body)
	}
	// The link sent before the block, and the form after it.
	if w := signedOutPost(h, "/api/password-reset/check", `{"token":"`+reset+`"}`, "localhost"); w.Code != 410 {
		t.Errorf("the reset link after the block: %d %s", w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != 202 {
		t.Errorf("the form: %d %s", w.Code, w.Body)
	}
	if texts := emailTexts(t, m, user); len(texts) != 1 {
		t.Errorf("emails after the block %q, want none more", texts)
	}
	if w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/reset", `{}`); w.Code != 409 || codeOf(w) != "admin.target_blocked" {
		t.Errorf("reset of a blocked account: %d %s", w.Code, w.Body)
	}

	if got := adminPost(t, h, cookie, user, "unblock", `{}`); got.BlockedMS != nil {
		t.Fatalf("after unblock %+v", got)
	}
	if w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`); w.Code != 200 || !signedInAs(t, h, session) {
		t.Errorf("sign-in after the unblock: %d %s", w.Code, w.Body)
	}
}

func TestAdminActionErrors(t *testing.T) {
	h, m, admin, cookie, user := adminApp(t)
	other := testkit.Admin(t, m.Store.DB)
	deleted, err := m.Store.CreateAccount("weg@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, m.Store, `UPDATE users SET deleted_at = now() WHERE id = $1`, deleted)
	post := func(target, action, body string) (int, string) {
		w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+target+"/"+action, body)
		return w.Code, codeOf(w)
	}
	cases := []struct {
		target, action, body string
		status               int
		code                 string
	}{
		{admin, "sign-out", `{}`, 403, "admin.self"},
		{admin, "reset", `{}`, 403, "admin.self"},
		{admin, "block", `{}`, 403, "admin.self"},
		{admin, "unblock", `{}`, 403, "admin.self"},
		{admin, "delete", `{"password":"` + adminPassword + `"}`, 403, "admin.self"},
		{other, "reset", `{}`, 403, "admin.target_admin"},
		{other, "block", `{}`, 403, "admin.target_admin"},
		{other, "delete", `{"password":"` + adminPassword + `"}`, 403, "admin.target_admin"},
		{deleted, "sign-out", `{}`, 409, "admin.target_deleted"},
		{deleted, "reset", `{}`, 409, "admin.target_deleted"},
		{deleted, "block", `{}`, 409, "admin.target_deleted"},
		{"0192f3a4-0000-7000-8000-000000000009", "block", `{}`, 404, "admin.not_found"},
		{"not-an-id", "sign-out", `{}`, 404, "admin.not_found"},
		{"0192F3A4-0000-7000-8000-000000000009", "sign-out", `{}`, 404, "admin.not_found"},
		{user, "sign-out", `{"x":1}`, 400, "web.json_invalid"},
		{user, "block", ``, 400, "web.json_invalid"},
		{user, "delete", `{}x`, 400, "web.json_one"},
	}
	for _, tc := range cases {
		if status, code := post(tc.target, tc.action, tc.body); status != tc.status || code != tc.code {
			t.Errorf("%s %s %s: %d %s, want %d %s", tc.action, tc.target, tc.body, status, code, tc.status, tc.code)
		}
	}
	// Another admin may be signed out; the refusals asked for no password.
	if status, _ := post(other, "sign-out", `{}`); status != 200 {
		t.Errorf("sign-out of another admin: %d", status)
	}
	var attempts int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM login_attempts WHERE failures > 0`).Scan(&attempts); err != nil || attempts != 0 {
		t.Errorf("the refusals counted as password attempts: %d (%v)", attempts, err)
	}
	// Three reset emails an hour, the form's included.
	for i := range 3 {
		if status, code := post(user, "reset", `{}`); status != 200 {
			t.Fatalf("reset %d: %d %s", i+1, status, code)
		}
	}
	if status, code := post(user, "reset", `{}`); status != 409 || code != "admin.reset_recent" {
		t.Errorf("the fourth reset: %d %s", status, code)
	}
}

func TestAdminDeleteNeedsTheAdminsPassword(t *testing.T) {
	h, m, _, cookie, user := adminApp(t)
	session := sessionFor(t, m.Store, user)
	// The account's own password is no use: it is the admin's that counts.
	if w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/delete", `{"password":"old password 123"}`); w.Code != 403 || codeOf(w) != "account.wrong_password" {
		t.Fatalf("the account's password: %d %s", w.Code, w.Body)
	}
	if !signedInAs(t, h, session) {
		t.Fatal("a wrong password deleted the account")
	}
	got := adminPost(t, h, cookie, user, "delete", `{"password":"`+adminPassword+`"}`)
	if got.DeletedMS == nil || got.Products != 0 || got.Sessions != 0 || signedInAs(t, h, session) {
		t.Fatalf("after delete %+v", got)
	}
	kinds := []string{}
	rows, err := m.Store.DB.Query(t.Context(), `SELECT kind FROM emails WHERE user_id = $1`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var kind string
		_ = rows.Scan(&kind)
		kinds = append(kinds, kind)
	}
	rows.Close()
	if !slices.Equal(kinds, []string{"account_deleted"}) {
		t.Errorf("emails %v, want the deleted email", kinds)
	}
	if w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/delete", `{"password":"`+adminPassword+`"}`); w.Code != 409 || codeOf(w) != "admin.target_deleted" {
		t.Errorf("a second delete: %d %s", w.Code, w.Body)
	}
	// Its owner can restore it by signing in, as after deleting it themselves.
	w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123","restore":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"restored":{`) || !signedInAs(t, h, session) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
}

// A blocked account that was deleted stays deleted: its right password learns
// it is blocked before any restore, and clears none of the wrong passwords
// before it.
func TestBlockedAccountIsNotRestoredBySigningIn(t *testing.T) {
	h, _, _, cookie, user := adminApp(t)
	adminPost(t, h, cookie, user, "block", `{}`)
	adminPost(t, h, cookie, user, "delete", `{"password":"`+adminPassword+`"}`)
	for i := range loginAttempts - 1 {
		if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"wrong password 0"}`); w.Code != 401 {
			t.Fatalf("wrong password %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w, session := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123","restore":true}`)
	if w.Code != 403 || codeOf(w) != "account.blocked" || session != "" {
		t.Fatalf("restore of a blocked account: %d %s %q", w.Code, w.Body, session)
	}
	w, _ = as(h, cookie, "GET", "/api/admin/accounts", "")
	var list struct{ Accounts []adminAccountJSON }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Accounts, func(a adminAccountJSON) bool { return a.ID == user })
	if i < 0 || list.Accounts[i].DeletedMS == nil || list.Accounts[i].BlockedMS == nil || list.Accounts[i].Sessions != 0 {
		t.Errorf("after the sign-in %+v, want it still deleted and blocked", list.Accounts)
	}
	if w, _ := as(h, "", "POST", "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`); w.Code != 429 {
		t.Errorf("after %d wrong passwords and a blocked account's right one: %d %s, want 429", loginAttempts-1, w.Code, w.Body)
	}
}

// Wrong passwords count like sign-in's: after five, the sixth try waits.
func TestAdminDeleteLocksOutWrongPasswords(t *testing.T) {
	h, _, _, cookie, user := adminApp(t)
	for i := range loginAttempts {
		if w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/delete", `{"password":"wrong password 0"}`); w.Code != 403 || codeOf(w) != "account.wrong_password" {
			t.Fatalf("wrong password %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w, _ := as(h, cookie, "POST", "/api/admin/accounts/"+user+"/delete", `{"password":"`+adminPassword+`"}`)
	if w.Code != 429 || codeOf(w) != "web.signin_limit" {
		t.Fatalf("after %d wrong passwords: %d %s", loginAttempts, w.Code, w.Body)
	}
}

// Without APP_URL no reset link works, so the admin page says so.
func TestAdminResetNeedsTheSiteAddress(t *testing.T) {
	_, m, _, cookie, user := adminApp(t)
	t.Setenv("APP_URL", "")
	if w, _ := as(AppHandler(m), cookie, "POST", "/api/admin/accounts/"+user+"/reset", `{}`); w.Code != 503 || codeOf(w) != "admin.reset_unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
