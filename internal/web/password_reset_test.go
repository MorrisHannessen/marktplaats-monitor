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
	"marktplaats-monitor/internal/mail"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/testkit"
)

// resetApp is the app with a site address and a short answer time, and a
// normal account ik@voorbeeld.nl with password "old password 123".
func resetApp(t *testing.T) (http.Handler, *monitor.Manager, string) {
	t.Helper()
	m := testManager(t)
	t.Setenv("APP_URL", "https://monitor.example/")
	saved := resetAnswerTime
	resetAnswerTime = 50 * time.Millisecond
	t.Cleanup(func() { resetAnswerTime = saved })
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	return AppHandler(m), m, user
}

// signedOutPost sends a POST as a browser without a session, from host.
func signedOutPost(h http.Handler, path, body, host string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://"+host+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrfFor(""))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func emailTexts(t *testing.T, m *monitor.Manager, user string) []string {
	t.Helper()
	rows, err := m.Store.DB.Query(t.Context(), `SELECT text_body FROM emails WHERE user_id = $1 ORDER BY created_at, id`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var texts []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text)
	}
	return texts
}

var resetToken = regexp.MustCompile(`#t=([0-9a-f]{64})`)

func TestResetRequestAnswersTheSameForEveryone(t *testing.T) {
	h, m, user := resetApp(t)
	admin := testkit.Admin(t, m.Store.DB)
	var bodies []string
	for _, email := range []string{"nobody@example.com", testkit.AdminEmail, "ik@voorbeeld.nl"} {
		start := time.Now()
		w := signedOutPost(h, "/api/password-reset", `{"email":"`+email+`"}`, "localhost")
		if w.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s", email, w.Code, w.Body)
		}
		if took := time.Since(start); took < resetAnswerTime {
			t.Errorf("%s answered after %v, before the padded %v", email, took, resetAnswerTime)
		}
		bodies = append(bodies, w.Body.String())
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] || !strings.Contains(bodies[0], `"status":"sent"`) {
		t.Fatalf("answers differ: %q", bodies)
	}
	if texts := emailTexts(t, m, admin); len(texts) != 0 {
		t.Fatal("the form emailed an admin")
	}
	texts := emailTexts(t, m, user)
	if len(texts) != 1 || !strings.Contains(texts[0], "https://monitor.example/nieuw-wachtwoord#t=") {
		t.Fatalf("emails %q, want one reset link on APP_URL", texts)
	}
	// An address that can't be one gets the sign-up error.
	if w := signedOutPost(h, "/api/password-reset", `{"email":"no address"}`, "localhost"); w.Code != 400 || !strings.Contains(w.Body.String(), "Vul een geldig e-mailadres in") {
		t.Fatalf("invalid address: %d %s", w.Code, w.Body)
	}
}

// A request with a forged Host still gets a link on APP_URL.
func TestResetLinkIgnoresTheHostHeader(t *testing.T) {
	m := testManager(t)
	t.Setenv("APP_HOSTS", "evil.example")
	t.Setenv("APP_URL", "https://monitor.example")
	saved := resetAnswerTime
	resetAnswerTime = 0
	t.Cleanup(func() { resetAnswerTime = saved })
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "old password 123", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	if w := signedOutPost(AppHandler(m), "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "evil.example"); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	texts := emailTexts(t, m, user)
	if len(texts) != 1 || strings.Contains(texts[0], "evil.example") || !strings.Contains(texts[0], "https://monitor.example/nieuw-wachtwoord#t=") {
		t.Fatalf("email %q, want a link on APP_URL only", texts)
	}
}

func TestResetRequestsPerIPAreLimited(t *testing.T) {
	h, _, _ := resetApp(t)
	for i := range resetsPerHour {
		if w := signedOutPost(h, "/api/password-reset", `{"email":"nobody@example.com"}`, "localhost"); w.Code != http.StatusAccepted {
			t.Fatalf("request %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w := signedOutPost(h, "/api/password-reset", `{"email":"nobody@example.com"}`, "localhost")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "Te veel aanvragen vanaf deze verbinding") {
		t.Fatalf("request %d: %d %s, want 429", resetsPerHour+1, w.Code, w.Body)
	}
}

func TestResetLinkCheckAndConfirm(t *testing.T) {
	h, m, user := resetApp(t)
	cookie := sessionFor(t, m.Store, user)
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body)
	}
	token := resetToken.FindStringSubmatch(emailTexts(t, m, user)[0])[1]

	w := signedOutPost(h, "/api/password-reset/check", `{"token":"`+token+`"}`, "localhost")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	// Checking uses nothing; a password that breaks the rule leaves the link too.
	w = signedOutPost(h, "/api/password-reset/confirm", `{"token":"`+token+`","password":"short"}`, "localhost")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "minimaal 10 tekens") {
		t.Fatalf("short password: %d %s", w.Code, w.Body)
	}
	w = signedOutPost(h, "/api/password-reset/confirm", `{"token":"`+token+`","password":"new password 456"}`, "localhost")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"email":"ik@voorbeeld.nl"`) {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	if setCookie := w.Header().Get("Set-Cookie"); !strings.Contains(setCookie, sessionCookie+"=;") {
		t.Errorf("Set-Cookie %q, want the session cookie cleared", setCookie)
	}
	// The session from before is gone, and only the new password signs in.
	if got := apiRequest(signedIn(h, cookie), "GET", "/api/session", "", "", ""); strings.Contains(got.Body.String(), `"authenticated":true`) {
		t.Fatal("a session from before the reset still works")
	}
	if w := signedOutPost(h, "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`, "localhost"); w.Code != 401 {
		t.Fatalf("old password: %d", w.Code)
	}
	if w := signedOutPost(h, "/api/login", `{"username":"ik@voorbeeld.nl","password":"new password 456"}`, "localhost"); w.Code != 200 {
		t.Fatalf("new password: %d %s", w.Code, w.Body)
	}
	if texts := emailTexts(t, m, user); len(texts) != 2 || !strings.Contains(texts[1], "is op ") || !strings.Contains(texts[1], " gewijzigd. Je bent op al je apparaten uitgelogd.") {
		t.Fatalf("emails %q, want the changed email after the reset", texts)
	}
	// Once.
	for path, body := range map[string]string{
		"/api/password-reset/check":   `{"token":"` + token + `"}`,
		"/api/password-reset/confirm": `{"token":"` + token + `","password":"another password 789"}`,
	} {
		w = signedOutPost(h, path, body, "localhost")
		var answer struct{ Error, Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &answer)
		if w.Code != http.StatusGone || answer.Code != "account.reset_link_invalid" || !strings.Contains(answer.Error, "Deze link werkt niet meer") {
			t.Fatalf("%s with a used link: %d %s", path, w.Code, w.Body)
		}
	}
}

// Wrong tokens count as failed sign-ins, so they lock the IP out like wrong
// passwords do.
func TestWrongResetTokensLockTheIPOut(t *testing.T) {
	h, _, _ := resetApp(t)
	wrong := `{"token":"` + strings.Repeat("ab", 32) + `"}`
	for i := range loginAttempts {
		if w := signedOutPost(h, "/api/password-reset/check", wrong, "localhost"); w.Code != http.StatusGone {
			t.Fatalf("wrong token %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if w := signedOutPost(h, "/api/password-reset/check", wrong, "localhost"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d wrong tokens: %d %s, want 429", loginAttempts, w.Code, w.Body)
	}
	if w := signedOutPost(h, "/api/login", `{"username":"ik@voorbeeld.nl","password":"old password 123"}`, "localhost"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("sign-in during the lockout: %d, want 429", w.Code)
	}
}

// Without APP_URL there is no link to send: the answer stays the same, and
// nothing is queued.
func TestResetWithoutASiteAddressSendsNothing(t *testing.T) {
	_, m, user := resetApp(t)
	t.Setenv("APP_URL", "")
	h := AppHandler(m)
	if w := signedOutPost(h, "/api/password-reset", `{"email":"ik@voorbeeld.nl"}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if texts := emailTexts(t, m, user); len(texts) != 0 {
		t.Fatalf("queued %q without APP_URL", texts)
	}
}

func TestSiteAddressMustBeAnOrigin(t *testing.T) {
	for value, ok := range map[string]bool{
		"": true, "https://monitor.example": true, "https://monitor.example/": true, "http://localhost:8080": true,
		"monitor.example": false, "https://monitor.example/app": false, "ftp://monitor.example": false, "https://monitor.example/?a=1": false, "https://user@monitor.example": false,
	} {
		t.Setenv("APP_URL", value)
		if err := CheckEnv(); (err == nil) != ok {
			t.Errorf("APP_URL=%q: %v", value, err)
		}
	}
}

// The emails link to pages the app has, in both languages.
func TestEmailLinksAreAppPages(t *testing.T) {
	for dutch, english := range mail.Pages() {
		if englishPage[dutch] != english {
			t.Errorf("mail links %s to %s, the app has %q", dutch, english, englishPage[dutch])
		}
	}
}
