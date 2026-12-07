package mail

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/i18n"
)

func TestResetEmail(t *testing.T) {
	link := ResetLink("https://monitor.example", i18n.NL, strings.Repeat("ab", 32))
	if link != "https://monitor.example/nieuw-wachtwoord#t="+strings.Repeat("ab", 32) {
		t.Fatalf("link %q", link)
	}
	m := PasswordReset(i18n.NL, "ik@voorbeeld.nl", link)
	if m.Subject != "Kies een nieuw wachtwoord" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"Hoi,", "(ik@voorbeeld.nl)", "Nieuw wachtwoord kiezen:\n" + link, "De link werkt één uur en één keer.", "Je wachtwoord blijft hetzelfde."} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text has no %q:\n%s", want, m.Text)
		}
	}
	for _, want := range []string{`<html lang="nl">`, `href="` + link + `"`, ">Nieuw wachtwoord kiezen</a>", "Werkt de knop niet?"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("HTML has no %q:\n%s", want, m.HTML)
		}
	}
	// No images, tracking pixels or outside resources.
	for _, unwanted := range []string{"<img", "<script", "src="} {
		if strings.Contains(m.HTML, unwanted) {
			t.Errorf("HTML has %q", unwanted)
		}
	}
	en := PasswordReset(i18n.EN, "me@example.com", ResetLink("https://monitor.example", i18n.EN, "t"))
	if en.Subject != "Choose a new password" || !strings.Contains(en.Text, "https://monitor.example/en/new-password#t=t") || !strings.Contains(en.HTML, `<html lang="en">`) {
		t.Errorf("English email %+v", en)
	}
}

// What the account shows is escaped in the HTML: it comes from the database.
func TestHTMLIsEscaped(t *testing.T) {
	m := PasswordReset(i18n.NL, `a"<b>@example.com`, "https://monitor.example/nieuw-wachtwoord#t=x")
	if strings.Contains(m.HTML, "<b>") || !strings.Contains(m.HTML, "&lt;b&gt;") {
		t.Fatalf("HTML not escaped:\n%s", m.HTML)
	}
}

// An admin's delete says who did it, never "you deleted", and offers the
// restore only when signing in can do it: not for a blocked account.
func TestDeletedByAdminEmail(t *testing.T) {
	when := time.Date(2026, 11, 2, 20, 40, 0, 0, time.UTC)
	m := AccountDeletedByAdmin(i18n.NL, "https://monitor.example", when, true)
	for _, want := range []string{"Een beheerder van Marktplaats Monitor heeft je account op 2 november om 21:40 verwijderd.", "Account herstellen", "https://monitor.example/inloggen", "https://monitor.example/contact"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text has no %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "Je hebt je account") || strings.Contains(m.Text, "/wachtwoord-vergeten") {
		t.Errorf("text reads as if the owner deleted it:\n%s", m.Text)
	}
	blocked := AccountDeletedByAdmin(i18n.EN, "https://monitor.example", when, false)
	if strings.Contains(blocked.Text, "Restore account") || strings.Contains(blocked.Text, "/en/log-in") || !strings.Contains(blocked.Text, "https://monitor.example/en/contact") {
		t.Errorf("a blocked account's text offers a restore or no contact:\n%s", blocked.Text)
	}
}

func TestChangedEmailSaysWhenInDutchTime(t *testing.T) {
	// 20:40 UTC on 2 November is 21:40 in Amsterdam (winter time).
	when := time.Date(2026, 11, 2, 20, 40, 0, 0, time.UTC)
	m := PasswordChanged(i18n.NL, "ik@voorbeeld.nl", "https://monitor.example", when, false, false)
	for _, want := range []string{"is op 2 november om 21:40 gewijzigd", "Je bent op al je apparaten uitgelogd.", "https://monitor.example/wachtwoord-vergeten", "En laat het ons weten via https://monitor.example/contact."} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text has no %q:\n%s", want, m.Text)
		}
	}
	en := PasswordChanged(i18n.EN, "me@example.com", "https://monitor.example", time.Date(2026, 7, 1, 8, 5, 0, 0, time.UTC), false, false)
	if !strings.Contains(en.Text, "was changed on 1 July at 10:05") || !strings.Contains(en.Text, "https://monitor.example/en/forgot-password") {
		t.Errorf("English text:\n%s", en.Text)
	}
	// The form doesn't work for an admin: the email says to use the server.
	admin := PasswordChanged(i18n.NL, "beheer@voorbeeld.nl", "https://monitor.example", when, true, false)
	if !strings.Contains(admin.Text, "reset-password") || strings.Contains(admin.Text, "/wachtwoord-vergeten") {
		t.Errorf("admin text:\n%s", admin.Text)
	}
}

// MAIL_ENABLED is on unless it says false; anything else stops the app.
func TestEnabledFromEnv(t *testing.T) {
	for value, want := range map[string]bool{"": true, "true": true, "TRUE": true, " true ": true, "false": false, "False": false, " false\n": false} {
		t.Setenv("MAIL_ENABLED", value)
		if on, err := EnabledFromEnv(); err != nil || on != want {
			t.Errorf("%q: %v %v, want %v", value, on, err, want)
		}
	}
	for _, value := range []string{"0", "1", "yes", "no", "off", "on", "disabled", "flase"} {
		t.Setenv("MAIL_ENABLED", value)
		if _, err := EnabledFromEnv(); err == nil || !strings.Contains(err.Error(), "MAIL_ENABLED") {
			t.Errorf("%q: %v, want an error that names MAIL_ENABLED", value, err)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	set := func(values map[string]string) {
		for _, key := range []string{"SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "SMTP_TLS", "MAIL_FROM", "MAIL_REPLY_TO"} {
			t.Setenv(key, values[key])
		}
	}
	set(nil)
	if c, err := ConfigFromEnv(); c != nil || err != nil {
		t.Fatalf("without SMTP_HOST: %+v %v, want nothing to send with", c, err)
	}
	set(map[string]string{"SMTP_HOST": "smtp.example", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "MAIL_FROM": "Marktplaats Monitor <noreply@monitor.example>", "MAIL_REPLY_TO": "hallo@monitor.example"})
	c, err := ConfigFromEnv()
	if err != nil || c.Port != 587 || !c.StartTLS || c.From.Name != "Marktplaats Monitor" || c.From.Address != "noreply@monitor.example" || c.ReplyTo.Address != "hallo@monitor.example" || c.domain() != "monitor.example" {
		t.Fatalf("%+v %v", c, err)
	}
	for name, values := range map[string]map[string]string{
		"no sender":             {"SMTP_HOST": "smtp.example"},
		"a bad port":            {"SMTP_HOST": "smtp.example", "SMTP_PORT": "smtp", "MAIL_FROM": "noreply@monitor.example"},
		"a user, no password":   {"SMTP_HOST": "smtp.example", "SMTP_USERNAME": "u", "MAIL_FROM": "noreply@monitor.example"},
		"a password, no TLS":    {"SMTP_HOST": "mailpit", "SMTP_TLS": "none", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "MAIL_FROM": "noreply@monitor.example"},
		"an unknown TLS value":  {"SMTP_HOST": "smtp.example", "SMTP_TLS": "maybe", "MAIL_FROM": "noreply@monitor.example"},
		"no TLS to a real host": {"SMTP_HOST": "smtp.example", "SMTP_TLS": "none", "MAIL_FROM": "noreply@monitor.example"},
	} {
		set(values)
		if _, err := ConfigFromEnv(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	set(map[string]string{"SMTP_HOST": "mailpit", "SMTP_PORT": "1025", "SMTP_TLS": "none", "MAIL_FROM": "noreply@monitor.example"})
	if c, err := ConfigFromEnv(); err != nil || c.StartTLS || c.Port != 1025 {
		t.Fatalf("Mailpit: %+v %v", c, err)
	}
}

func TestFallbackConfigFromEnv(t *testing.T) {
	set := func(values map[string]string) {
		for _, key := range []string{"SMTP_HOST", "SMTP_FALLBACK_HOST", "SMTP_FALLBACK_PORT", "SMTP_FALLBACK_USERNAME", "SMTP_FALLBACK_PASSWORD", "SMTP_FALLBACK_TLS", "MAIL_FROM", "MAIL_REPLY_TO"} {
			t.Setenv(key, values[key])
		}
	}
	set(map[string]string{"SMTP_HOST": "smtp.first.example", "MAIL_FROM": "noreply@monitor.example"})
	if c, err := FallbackConfigFromEnv(); c != nil || err != nil {
		t.Fatalf("without SMTP_FALLBACK_HOST: %+v %v, want no second provider", c, err)
	}
	set(map[string]string{"SMTP_HOST": "smtp.first.example", "SMTP_FALLBACK_HOST": "smtp.second.example", "SMTP_FALLBACK_PORT": "2587", "SMTP_FALLBACK_USERNAME": "u", "SMTP_FALLBACK_PASSWORD": "p", "MAIL_FROM": "Marktplaats Monitor <noreply@monitor.example>", "MAIL_REPLY_TO": "hallo@monitor.example"})
	c, err := FallbackConfigFromEnv()
	if err != nil || c.Host != "smtp.second.example" || c.Port != 2587 || !c.StartTLS || c.Username != "u" || c.Password != "p" || c.From.Address != "noreply@monitor.example" || c.ReplyTo.Address != "hallo@monitor.example" {
		t.Fatalf("%+v %v", c, err)
	}
	for name, values := range map[string]map[string]string{
		"no first provider":     {"SMTP_FALLBACK_HOST": "smtp.second.example", "MAIL_FROM": "noreply@monitor.example"},
		"a user, no password":   {"SMTP_HOST": "smtp.first.example", "SMTP_FALLBACK_HOST": "smtp.second.example", "SMTP_FALLBACK_USERNAME": "u", "MAIL_FROM": "noreply@monitor.example"},
		"no TLS to a real host": {"SMTP_HOST": "smtp.first.example", "SMTP_FALLBACK_HOST": "smtp.second.example", "SMTP_FALLBACK_TLS": "none", "MAIL_FROM": "noreply@monitor.example"},
	} {
		set(values)
		_, err := FallbackConfigFromEnv()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if name != "no first provider" && !strings.Contains(err.Error(), "SMTP_FALLBACK_") {
			t.Errorf("%s: %v doesn't name the SMTP_FALLBACK_ setting", name, err)
		}
	}
}

// fakeSMTP is an SMTP server for one connection: it offers STARTTLS when it has
// a certificate, and keeps what it was sent.
type fakeSMTP struct {
	listener net.Listener
	tls      *tls.Config
	mu       sync.Mutex
	auth     string
	data     string
	done     chan struct{}
	// dropOn is a command, RSET or QUIT, on which the server drops the
	// connection without answering, after it took the email.
	dropOn string
}

func (f *fakeSMTP) drop() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dropOn
}

func newFakeSMTP(t *testing.T, withTLS *tls.Config) *fakeSMTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{listener: listener, tls: withTLS, done: make(chan struct{})}
	t.Cleanup(func() { listener.Close() })
	go f.serve()
	return f
}

func (f *fakeSMTP) port() int { return f.listener.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve() {
	defer close(f.done)
	conn, err := f.listener.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	reader, writer := bufio.NewReader(conn), bufio.NewWriter(conn)
	say := func(line string) { writer.WriteString(line + "\r\n"); writer.Flush() }
	say("220 fake ESMTP")
	secure := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command := strings.TrimRight(line, "\r\n")
		verb := strings.ToUpper(strings.SplitN(command, " ", 2)[0])
		switch {
		case verb == f.drop():
			return
		case verb == "EHLO" || verb == "HELO":
			lines := []string{"250-fake"}
			if f.tls != nil && !secure {
				lines = append(lines, "250-STARTTLS")
			}
			lines = append(lines, "250 AUTH PLAIN")
			for _, l := range lines {
				writer.WriteString(l + "\r\n")
			}
			writer.Flush()
		case verb == "STARTTLS" && f.tls != nil:
			say("220 go ahead")
			secured := tls.Server(conn, f.tls)
			if secured.Handshake() != nil {
				return
			}
			conn, secure = secured, true
			reader, writer = bufio.NewReader(conn), bufio.NewWriter(conn)
		case verb == "AUTH":
			f.mu.Lock()
			f.auth = command
			f.mu.Unlock()
			say("235 ok")
		case verb == "DATA":
			say("354 go on")
			var data strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(line, "."))
			}
			f.mu.Lock()
			f.data = data.String()
			f.mu.Unlock()
			say("250 queued")
		case verb == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// selfSigned returns a certificate for 127.0.0.1, and the client settings that
// trust only it.
func selfSigned(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
}

func testConfig(port int) Config {
	return Config{Host: "127.0.0.1", Port: port, Username: "user", Password: "secret", StartTLS: true,
		From: &netmail.Address{Name: "Marktplaats Monitor", Address: "noreply@monitor.example"}, ReplyTo: &netmail.Address{Address: "hallo@monitor.example"}}
}

// An RSET or QUIT that fails after the provider took the email isn't a
// failure: the outbox would send the email again, or through the fallback at
// once.
func TestAFailureAfterTheEmailWasTakenStillCountsAsSent(t *testing.T) {
	for _, verb := range []string{"RSET", "QUIT"} {
		t.Run(verb, func(t *testing.T) {
			serverTLS, clientTLS := selfSigned(t)
			server := newFakeSMTP(t, serverTLS)
			server.mu.Lock()
			server.dropOn = verb
			server.mu.Unlock()
			client := NewClient(testConfig(server.port()))
			client.tls = clientTLS
			message := PasswordChanged(i18n.NL, "ik@voorbeeld.nl", "https://monitor.example", time.Now(), false, false)
			if err := client.Send(t.Context(), Envelope{ID: "0190-drop", To: "ik@voorbeeld.nl", Message: message}); err != nil {
				t.Fatal(err)
			}
			<-server.done
			server.mu.Lock()
			defer server.mu.Unlock()
			if !strings.Contains(server.data, "0190-drop@monitor.example") {
				t.Errorf("the server didn't get the email:\n%s", server.data)
			}
		})
	}
}

// Dropped before the email was taken is a failure, to try again.
func TestAFailureBeforeTheEmailWasTakenIsAFailure(t *testing.T) {
	serverTLS, clientTLS := selfSigned(t)
	server := newFakeSMTP(t, serverTLS)
	server.mu.Lock()
	server.dropOn = "DATA"
	server.mu.Unlock()
	client := NewClient(testConfig(server.port()))
	client.tls = clientTLS
	message := PasswordChanged(i18n.NL, "ik@voorbeeld.nl", "https://monitor.example", time.Now(), false, false)
	if err := client.Send(t.Context(), Envelope{ID: "0190-data", To: "ik@voorbeeld.nl", Message: message}); err == nil {
		t.Fatal("accepted, want an error")
	}
}

func TestSendWithSTARTTLS(t *testing.T) {
	serverTLS, clientTLS := selfSigned(t)
	server := newFakeSMTP(t, serverTLS)
	client := NewClient(testConfig(server.port()))
	client.tls = clientTLS
	message := PasswordChanged(i18n.NL, "ik@voorbeeld.nl", "https://monitor.example", time.Now(), false, false)
	message.Subject = "Één keer gewijzigd" // non-ASCII must survive the trip
	if err := client.Send(t.Context(), Envelope{ID: "0190-abc", To: "ik@voorbeeld.nl", Message: message}); err != nil {
		t.Fatal(err)
	}
	<-server.done
	server.mu.Lock()
	defer server.mu.Unlock()
	if want := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00user\x00secret")); server.auth != want {
		t.Errorf("auth %q, want %q", server.auth, want)
	}
	parsed, err := netmail.ReadMessage(strings.NewReader(server.data))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	if err != nil || subject != "Één keer gewijzigd" {
		t.Errorf("subject %q (%v)", subject, err)
	}
	for header, want := range map[string]string{"To": "<ik@voorbeeld.nl>", "Reply-To": "<hallo@monitor.example>", "Message-Id": "<0190-abc@monitor.example>", "Auto-Submitted": "auto-generated"} {
		if got := parsed.Header.Get(header); got != want {
			t.Errorf("%s %q, want %q", header, got, want)
		}
	}
	if from := parsed.Header.Get("From"); !strings.Contains(from, "noreply@monitor.example") || !strings.Contains(from, "Marktplaats Monitor") {
		t.Errorf("From %q", from)
	}
	media, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil || media != "multipart/alternative" {
		t.Fatalf("Content-Type %q (%v)", parsed.Header.Get("Content-Type"), err)
	}
	parts := multipart.NewReader(parsed.Body, params["boundary"])
	var types []string
	for {
		part, err := parts.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		kind, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		types = append(types, kind)
	}
	if strings.Join(types, ",") != "text/plain,text/html" {
		t.Errorf("parts %v, want plain text then HTML", types)
	}
}

// An address the provider would read differently goes nowhere, not even to
// the server.
func TestSendRefusesAnAddressWithAName(t *testing.T) {
	client := NewClient(testConfig(1))
	for _, to := range []string{`"x"<victim@example.com>`, "Victim <victim@example.com>", "not an address"} {
		if err := client.Send(t.Context(), Envelope{ID: "1", To: to, Message: Message{Subject: "s", Text: "t", HTML: "h"}}); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%q: %v, want ErrBadAddress", to, err)
		}
	}
}

// A server that doesn't offer STARTTLS gets nothing: no password, no email.
func TestSendRefusesAServerWithoutSTARTTLS(t *testing.T) {
	server := newFakeSMTP(t, nil)
	client := NewClient(testConfig(server.port()))
	err := client.Send(t.Context(), Envelope{ID: "1", To: "ik@voorbeeld.nl", Message: Message{Subject: "s", Text: "t", HTML: "h"}})
	if err == nil {
		t.Fatal("sent without TLS")
	}
	<-server.done
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.auth != "" || server.data != "" {
		t.Fatalf("the server got auth %q and data %q", server.auth, server.data)
	}
}

// A message from the contact form is in Dutch whatever the visitor's language,
// says which language that was, and keeps the message's line breaks, escaped.
func TestContactEmail(t *testing.T) {
	m := Contact("bezoeker@voorbeeld.nl", i18n.EN, "Hallo,\n\nWerkt dit met <script>alert(1)</script>?")
	if m.Subject != "Bericht via de site van bezoeker@voorbeeld.nl" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"Van: bezoeker@voorbeeld.nl.", "Geschreven op de site in het Engels.", "Hallo,\n\nWerkt dit met <script>alert(1)</script>?", "automatisch verstuurd"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text has no %q:\n%s", want, m.Text)
		}
	}
	for _, want := range []string{`<html lang="nl">`, "Hallo,<br><br>Werkt dit met &lt;script&gt;alert(1)&lt;/script&gt;?"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("HTML has no %q:\n%s", want, m.HTML)
		}
	}
	if strings.Contains(m.HTML, "<script") {
		t.Errorf("HTML not escaped:\n%s", m.HTML)
	}
	if nl := Contact("a@b.nl", i18n.NL, "Een vraag."); !strings.Contains(nl.Text, "in het Nederlands.") {
		t.Errorf("Dutch page:\n%s", nl.Text)
	}
}

// The envelope's Reply-To replaces MAIL_REPLY_TO, so answering a message
// from the contact form goes to the visitor.
func TestSendWithTheEnvelopesReplyTo(t *testing.T) {
	serverTLS, clientTLS := selfSigned(t)
	server := newFakeSMTP(t, serverTLS)
	client := NewClient(testConfig(server.port()))
	client.tls = clientTLS
	e := Envelope{ID: "0190-def", To: "contact@monitor.example", ReplyTo: "bezoeker@voorbeeld.nl", Message: Contact("bezoeker@voorbeeld.nl", i18n.NL, "Een vraag.")}
	if err := client.Send(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	<-server.done
	server.mu.Lock()
	defer server.mu.Unlock()
	parsed, err := netmail.ReadMessage(strings.NewReader(server.data))
	if err != nil {
		t.Fatal(err)
	}
	for header, want := range map[string]string{"To": "<contact@monitor.example>", "Reply-To": "<bezoeker@voorbeeld.nl>"} {
		if got := parsed.Header.Get(header); got != want {
			t.Errorf("%s %q, want %q", header, got, want)
		}
	}
}

// A Reply-To the provider would read differently goes nowhere either.
func TestSendRefusesAReplyToWithAName(t *testing.T) {
	client := NewClient(testConfig(1))
	for _, replyTo := range []string{`"x"<victim@example.com>`, "Victim <victim@example.com>", "a@b.nl, c@d.nl"} {
		e := Envelope{ID: "1", To: "contact@monitor.example", ReplyTo: replyTo, Message: Message{Subject: "s", Text: "t", HTML: "h"}}
		if err := client.Send(t.Context(), e); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%q: %v, want ErrBadAddress", replyTo, err)
		}
	}
}

func TestContactFromEnv(t *testing.T) {
	for value, want := range map[string]string{"": "", " contact@monitor.example ": "contact@monitor.example"} {
		t.Setenv("CONTACT_EMAIL", value)
		if got, err := ContactFromEnv(); err != nil || got != want {
			t.Errorf("%q: %q %v", value, got, err)
		}
	}
	for _, value := range []string{"Contact <contact@monitor.example>", "geen adres", "a@b.nl, c@d.nl"} {
		t.Setenv("CONTACT_EMAIL", value)
		if _, err := ContactFromEnv(); err == nil {
			t.Errorf("%q: no error", value)
		}
	}
}

// Every example is a whole email, once per language, and holds nothing a
// template in Resend would read as a variable.
func TestExamples(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Examples() {
		key := e.Name + " " + string(e.Lang)
		if seen[key] {
			t.Errorf("%s twice", key)
		}
		seen[key] = true
		if e.Subject == "" || e.Text == "" || !strings.Contains(e.HTML, `<html lang="`+string(e.Lang)+`">`) {
			t.Errorf("%s: %+v", key, e.Message)
		}
		if strings.Contains(e.HTML, "{{") || strings.Contains(e.Text, "{{") {
			t.Errorf("%s has {{", key)
		}
	}
	if len(seen) != 27 {
		t.Errorf("%d examples, want 27", len(seen))
	}
}
