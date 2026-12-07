package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	netmail "net/mail"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Envelope is one email to send: the outbox row's ID (which becomes its
// Message-ID), the address, and the content.
type Envelope struct {
	ID string
	To string
	// ReplyTo replaces MAIL_REPLY_TO for this email when set: a visitor's
	// address on a message from the contact form, so answering goes to them.
	ReplyTo string
	Message
}

// Client sends email through the provider in its Config. It uses go-mail, not
// the standard library: Go has frozen net/smtp and points to outside packages.
type Client struct {
	config Config
	// tls replaces the default TLS settings; only tests set it, to trust their
	// own certificate.
	tls *tls.Config
}

// ErrBadAddress is an address the provider would read differently than it is
// stored, such as one with a display name in it. Sending it again won't help.
var ErrBadAddress = errors.New("not a plain email address")

// PlainAddress reports whether s is an email address and nothing else, read
// the same way by the provider: "x"<someone@example.com> would reach someone
// else, and Name <a@b.nl> carries a name.
func PlainAddress(s string) bool {
	parsed, err := netmail.ParseAddress(s)
	return err == nil && parsed.Name == "" && parsed.Address == s
}

// NewClient returns a client for c.
func NewClient(c Config) *Client { return &Client{config: c} }

// sendTimeout bounds each step of talking to the provider.
const sendTimeout = 10 * time.Second

// Send hands one email to the provider over a connection of its own: the
// outbox sends a few emails a minute at most. With StartTLS on, a server that
// doesn't offer STARTTLS is refused before anything is sent. The addresses
// only ever come from users.email, a sign-up, CONTACT_EMAIL or the contact
// form's checked address, none of which can hold a line break, so they can't
// add headers.
func (c *Client) Send(ctx context.Context, e Envelope) (err error) {
	// The email goes to exactly the address the account holds, or not at all,
	// and answers go to exactly the address the visitor typed.
	if !PlainAddress(e.To) || e.ReplyTo != "" && !PlainAddress(e.ReplyTo) {
		return ErrBadAddress
	}
	// go-mail leaves the connection open when a step after connecting fails,
	// such as a server without STARTTLS, so Send closes it then.
	var conn net.Conn
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		var dialer net.Dialer
		opened, err := dialer.DialContext(ctx, network, address)
		conn = opened
		return opened, err
	}
	defer func() {
		if err != nil && conn != nil {
			conn.Close()
		}
	}()
	options := []gomail.Option{gomail.WithPort(c.config.Port), gomail.WithTimeout(sendTimeout), gomail.WithHELO(c.config.domain()), gomail.WithDialContextFunc(dial)}
	if c.config.StartTLS {
		options = append(options, gomail.WithTLSPolicy(gomail.TLSMandatory))
		if c.tls != nil {
			options = append(options, gomail.WithTLSConfig(c.tls))
		}
	} else {
		options = append(options, gomail.WithTLSPolicy(gomail.NoTLS))
	}
	if c.config.Username != "" {
		options = append(options, gomail.WithSMTPAuth(gomail.SMTPAuthPlain), gomail.WithUsername(c.config.Username), gomail.WithPassword(c.config.Password))
	}
	client, err := gomail.NewClient(c.config.Host, options...)
	if err != nil {
		return err
	}
	msg := gomail.NewMsg()
	if err = msg.FromFormat(c.config.From.Name, c.config.From.Address); err != nil {
		return err
	}
	if err = msg.To(e.To); err != nil {
		return err
	}
	switch {
	case e.ReplyTo != "":
		if err = msg.ReplyTo(e.ReplyTo); err != nil {
			return err
		}
	case c.config.ReplyTo != nil:
		if err = msg.ReplyTo(c.config.ReplyTo.String()); err != nil {
			return err
		}
	}
	msg.Subject(e.Subject)
	msg.SetDate()
	msg.SetMessageIDWithValue(e.ID + "@" + c.config.domain())
	// Tells mail servers not to send out-of-office replies to it (RFC 3834).
	msg.SetGenHeader(gomail.Header("Auto-Submitted"), "auto-generated")
	msg.SetBodyString(gomail.TypeTextPlain, e.Text)
	msg.AddAlternativeString(gomail.TypeTextHTML, e.HTML)
	err = client.DialAndSendWithContext(ctx, msg)
	// The provider took the email (250 after DATA). An RSET or QUIT that fails
	// after that, which go-mail still reports as an error, doesn't undo it:
	// counting it as a failure would send the email again, or through the
	// fallback at once. QUIT closes the connection either way, and the defer
	// above only closes it on an error.
	if err != nil && msg.IsDelivered() {
		if conn != nil {
			conn.Close()
		}
		return nil
	}
	return err
}
