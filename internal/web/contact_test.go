package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/monitor"
	"marktplaats-monitor/internal/store"
)

const contactAddress = "contact@monitor.example"

// contactApp is the app with CONTACT_EMAIL set.
func contactApp(t *testing.T) (http.Handler, *monitor.Manager) {
	t.Helper()
	m := testManager(t)
	t.Setenv("CONTACT_EMAIL", contactAddress)
	return AppHandler(m), m
}

type contactRow struct {
	Address, ReplyTo, Kind, Subject, Text, HTML string
	Owned                                       bool
}

func contactEmails(t *testing.T, m *monitor.Manager) []contactRow {
	t.Helper()
	rows, err := m.Store.DB.Query(t.Context(), `SELECT address, coalesce(reply_to, ''), kind, subject, text_body, html_body, user_id IS NOT NULL OR signup_id IS NOT NULL FROM emails ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var emails []contactRow
	for rows.Next() {
		var e contactRow
		if err := rows.Scan(&e.Address, &e.ReplyTo, &e.Kind, &e.Subject, &e.Text, &e.HTML, &e.Owned); err != nil {
			t.Fatal(err)
		}
		emails = append(emails, e)
	}
	return emails
}

// A message goes to CONTACT_EMAIL, in Dutch, with the visitor's address as
// its Reply-To and the language of the page they wrote from. The log has
// neither the address nor the text.
func TestContactQueuesAnEmailToUs(t *testing.T) {
	h, m := contactApp(t)
	var logs bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })

	w := requestIn(h, "en", "POST", "/api/contact", `{"email":"  bezoeker@voorbeeld.nl ","message":"  Werkt dit ook\r\nvoor <b>Duitsland</b>?  ","website":""}`, csrfFor(""))
	if w.Code != http.StatusAccepted || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	emails := contactEmails(t, m)
	if len(emails) != 1 {
		t.Fatalf("%d emails, want 1", len(emails))
	}
	e := emails[0]
	if e.Address != contactAddress || e.ReplyTo != "bezoeker@voorbeeld.nl" || e.Kind != "contact" || e.Owned {
		t.Fatalf("email %+v", e)
	}
	if e.Subject != "Bericht via de site van bezoeker@voorbeeld.nl" {
		t.Errorf("subject %q", e.Subject)
	}
	for _, want := range []string{"Van: bezoeker@voorbeeld.nl.", "in het Engels", "Werkt dit ook\nvoor <b>Duitsland</b>?\n\n"} {
		if !strings.Contains(e.Text, want) {
			t.Errorf("text has no %q:\n%s", want, e.Text)
		}
	}
	if !strings.Contains(e.HTML, "Werkt dit ook<br>voor &lt;b&gt;Duitsland&lt;/b&gt;?") || strings.Contains(e.HTML, "<b>") {
		t.Errorf("HTML:\n%s", e.HTML)
	}
	if strings.Contains(logs.String(), "voorbeeld.nl") || strings.Contains(logs.String(), "Duitsland") || !strings.Contains(logs.String(), "contact message queued") {
		t.Errorf("log:\n%s", logs.String())
	}
	// From a Dutch page it says so.
	if w := requestIn(h, "nl", "POST", "/api/contact", `{"email":"ander@voorbeeld.nl","message":"Een tweede vraag.","website":""}`, csrfFor("")); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if emails := contactEmails(t, m); len(emails) != 2 || !strings.Contains(emails[1].Text, "in het Nederlands") {
		t.Fatalf("emails %+v", emails)
	}
}

// A signed-in visitor sends one the same way, with the CSRF token of their
// session; without the right token or from another site nothing goes out.
func TestContactKeepsTheChecksOfEveryPost(t *testing.T) {
	h, m := contactApp(t)
	user, err := m.Store.CreateAccount("ik@voorbeeld.nl", "old password 123", "nl")
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	body := `{"email":"ik@voorbeeld.nl","message":"Een vraag van een account.","website":""}`
	if w, _ := as(h, cookie, "POST", "/api/contact", body); w.Code != http.StatusAccepted {
		t.Fatalf("signed in: %d %s", w.Code, w.Body)
	}
	if w := requestIn(h, "nl", "POST", "/api/contact", body, "wrong"); w.Code != 403 || codeOf(w) != "web.page_outdated" {
		t.Errorf("wrong CSRF token: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequest("POST", "http://localhost/api/contact", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrfFor(""))
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 || codeOf(w) != "web.cross_origin" {
		t.Errorf("cross-site: %d %s", w.Code, w.Body)
	}
	if w := requestIn(h, "nl", "POST", "/api/contact", `{"email":"ik@voorbeeld.nl","message":"Een vraag met meer velden.","website":"","name":"x"}`, csrfFor("")); w.Code != 400 || codeOf(w) != "web.json_invalid" {
		t.Errorf("unknown field: %d %s", w.Code, w.Body)
	}
	if n := len(contactEmails(t, m)); n != 1 {
		t.Fatalf("%d emails, want 1", n)
	}
}

// The hidden field filled in is a bot: the same answer, and nothing queued,
// whatever else it sent.
func TestContactHoneypot(t *testing.T) {
	h, m := contactApp(t)
	for _, body := range []string{
		`{"email":"bot@voorbeeld.nl","message":"Koop goedkope horloges!","website":"https://spam.example"}`,
		`{"email":"geen adres","message":"kort","website":"x"}`,
	} {
		w := signedOutPost(h, "/api/contact", body, "localhost")
		if w.Code != http.StatusAccepted || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if n := len(contactEmails(t, m)); n != 0 {
		t.Fatalf("%d emails queued for a bot", n)
	}
}

func TestContactChecksTheForm(t *testing.T) {
	h, m := contactApp(t)
	long := strings.Repeat("é", contactMax+1)
	for _, c := range []struct{ body, code, text string }{
		{`{"email":"geen-adres","message":"Een goede vraag.","website":""}`, "contact.email_invalid", "Vul een geldig e-mailadres in"},
		{`{"email":"","message":"Een goede vraag.","website":""}`, "contact.email_invalid", ""},
		{`{"email":"x\"<a@b.nl>","message":"Een goede vraag.","website":""}`, "contact.email_invalid", ""},
		{`{"email":"Naam <a@b.nl>","message":"Een goede vraag.","website":""}`, "contact.email_invalid", ""},
		{`{"email":"a@b.nl","message":"   kort   ","website":""}`, "contact.message_short", "minimaal 10 tekens"},
		{`{"email":"a@b.nl","message":"","website":""}`, "contact.message_short", ""},
		{`{"email":"a@b.nl","message":"` + long + `","website":""}`, "contact.message_long", "maximaal 4000 tekens"},
	} {
		w := signedOutPost(h, "/api/contact", c.body, "localhost")
		if text, code := errorBody(t, w); w.Code != 400 || code != c.code || !strings.Contains(text, c.text) {
			t.Errorf("%.80s: %d %s", c.body, w.Code, w.Body)
		}
	}
	// Exactly the limits pass: characters, not bytes.
	for _, message := range []string{strings.Repeat("é", contactMin), strings.Repeat("é", contactMax)} {
		if w := signedOutPost(h, "/api/contact", `{"email":"a@b.nl","message":"`+message+`","website":""}`, "localhost"); w.Code != http.StatusAccepted {
			t.Errorf("%d characters: %d %s", len([]rune(message)), w.Code, w.Body)
		}
	}
	if w := requestIn(h, "en", "POST", "/api/contact", `{"email":"a@b.nl","message":"short","website":""}`, csrfFor("")); w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body)
	} else if text, _ := errorBody(t, w); text != "Write a little more: at least 10 characters." {
		t.Errorf("English: %q", text)
	}
	if n := len(contactEmails(t, m)); n != 2 {
		t.Fatalf("%d emails, want the 2 at the limits", n)
	}
}

func TestContactsPerIPAreLimited(t *testing.T) {
	h, m := contactApp(t)
	body := `{"email":"a@b.nl","message":"Nog een vraag.","website":""}`
	for i := range contactsPerHour {
		if w := signedOutPost(h, "/api/contact", body, "localhost"); w.Code != http.StatusAccepted {
			t.Fatalf("message %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	w := signedOutPost(h, "/api/contact", body, "localhost")
	if w.Code != http.StatusTooManyRequests || codeOf(w) != "contact.limit" || w.Header().Get("Retry-After") != "3600" {
		t.Fatalf("message %d: %d %s, want 429", contactsPerHour+1, w.Code, w.Body)
	}
	if n := len(contactEmails(t, m)); n != contactsPerHour {
		t.Fatalf("%d emails, want %d", n, contactsPerHour)
	}
	// The limit is the form's own: the reset form still works from this IP.
	t.Setenv("APP_URL", "https://monitor.example")
	saved := resetAnswerTime
	resetAnswerTime = 0
	t.Cleanup(func() { resetAnswerTime = saved })
	if w := signedOutPost(AppHandler(m), "/api/password-reset", `{"email":"nobody@example.com"}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatalf("reset form: %d %s", w.Code, w.Body)
	}
}

// The messages from all signed-out IPs together have a cap a day, so the
// provider's quota stays for sign-up codes and reset links. No IP is counted
// for it.
func TestContactsPerDayAreCapped(t *testing.T) {
	h, m := contactApp(t)
	if w := signedOutPost(h, "/api/contact", `{"email":"a@b.nl","message":"Een eerste vraag.","website":""}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatalf("first message: %d %s", w.Code, w.Body)
	}
	execSQL(t, m.Store, `UPDATE code_limits SET count = $1 WHERE key = 'contact:*'`, store.ContactsPerDay)
	w := signedOutPost(h, "/api/contact", `{"email":"a@b.nl","message":"Nog een vraag.","website":""}`, "localhost")
	if w.Code != http.StatusTooManyRequests || codeOf(w) != "contact.busy" {
		t.Fatalf("%d %s, want 429 contact.busy", w.Code, w.Body)
	}
	var counted int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT coalesce(sum(contacts), 0) FROM login_attempts`).Scan(&counted); err != nil {
		t.Fatal(err)
	}
	if counted != 1 {
		t.Fatalf("%d counted for the IP, want only the first message's", counted)
	}
	// A signed-in account can still write: strangers can't shut it out
	// (#109). It has its own messages a day, apart from the signed-out ones.
	user, err := m.Store.CreateAccount("lid@b.nl", "long enough pw", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionFor(t, m.Store, user)
	execSQL(t, m.Store, `INSERT INTO code_limits (key, count, since) VALUES ($1, $2, now())`, "contact:"+user, store.ContactsPerAccountDay-1)
	body := `{"email":"lid@b.nl","message":"Een vraag van een lid.","website":""}`
	if w, _ := as(h, cookie, "POST", "/api/contact", body); w.Code != http.StatusAccepted {
		t.Fatalf("signed in on a full day: %d %s", w.Code, w.Body)
	}
	if w, _ := as(h, cookie, "POST", "/api/contact", body); w.Code != http.StatusTooManyRequests || codeOf(w) != "contact.busy" {
		t.Fatalf("past the account's messages: %d %s", w.Code, w.Body)
	}
	var signedOut int
	if err := m.Store.DB.QueryRow(t.Context(), `SELECT count FROM code_limits WHERE key = 'contact:*'`).Scan(&signedOut); err != nil || signedOut != store.ContactsPerDay {
		t.Fatalf("signed-out count %d %v, want %d", signedOut, err, store.ContactsPerDay)
	}
	// A day later, they no longer count.
	execSQL(t, m.Store, `UPDATE code_limits SET since = since - interval '1 day' WHERE key = 'contact:*'`)
	if w := signedOutPost(h, "/api/contact", `{"email":"a@b.nl","message":"Nog een vraag.","website":""}`, "localhost"); w.Code != http.StatusAccepted {
		t.Fatalf("a day later: %d %s", w.Code, w.Body)
	}
}

// Without email, or without CONTACT_EMAIL, the form says email is off and
// counts nothing.
func TestContactWithoutMail(t *testing.T) {
	body := `{"email":"a@b.nl","message":"Een goede vraag.","website":""}`
	t.Run("email off", func(t *testing.T) {
		_, m := contactApp(t)
		m.Store.MailOff = true
		h := AppHandler(m)
		w := signedOutPost(h, "/api/contact", body, "localhost")
		if text, code := errorBody(t, w); w.Code != http.StatusServiceUnavailable || code != "mail.off" || text != "E-mail staat nog uit, dus we kunnen nu geen mail sturen." {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if n := countRows(t, m, "emails"); n != 0 {
			t.Fatalf("%d emails", n)
		}
	})
	t.Run("no CONTACT_EMAIL", func(t *testing.T) {
		m := testManager(t)
		t.Setenv("CONTACT_EMAIL", "")
		h := AppHandler(m)
		for _, b := range []string{body, `{"email":"a@b.nl","message":"Een goede vraag.","website":"bot"}`} {
			if w := signedOutPost(h, "/api/contact", b, "localhost"); w.Code != http.StatusServiceUnavailable || codeOf(w) != "mail.off" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}
		var contacts int
		if err := m.Store.DB.QueryRow(t.Context(), `SELECT coalesce(sum(contacts), 0) FROM login_attempts`).Scan(&contacts); err != nil || contacts != 0 {
			t.Fatalf("counted %d %v", contacts, err)
		}
		if n := countRows(t, m, "emails"); n != 0 {
			t.Fatalf("%d emails", n)
		}
	})
}

// CONTACT_EMAIL is just an address: a name or a list stops the server.
func TestContactEmailFromEnv(t *testing.T) {
	for value, ok := range map[string]bool{
		"": true, "contact@marktplaats-monitor.com": true, " contact@monitor.example ": true,
		"Contact <contact@monitor.example>": false, "a@b.nl, c@d.nl": false, "geen adres": false,
	} {
		t.Setenv("CONTACT_EMAIL", value)
		f, err := frontFromEnv()
		if (err == nil) != ok || ok && f.contact != strings.TrimSpace(value) {
			t.Errorf("%q: %q %v", value, f.contact, err)
		}
		if (CheckEnv() == nil) != ok {
			t.Errorf("%q: CheckEnv %v", value, CheckEnv())
		}
	}
}
