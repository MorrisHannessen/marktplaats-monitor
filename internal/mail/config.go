package mail

import (
	"errors"
	"fmt"
	netmail "net/mail"
	"os"
	"strconv"
	"strings"
)

// Config is how the app reaches an email provider: plain SMTP on port 587,
// with STARTTLS required. Every provider supports that, so changing provider
// is a few settings and the DNS records, no code. There can be a second one
// (FallbackConfigFromEnv) for what the first refuses.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	// StartTLS is off only for a mail catcher on this machine (Mailpit, in the
	// dev profile of compose.yaml), and then there is no password to send.
	StartTLS bool
	From     *netmail.Address
	// ReplyTo is where answers go; nil leaves the header out.
	ReplyTo *netmail.Address
}

// EnabledFromEnv reads MAIL_ENABLED: unset, empty or "true" is email on,
// "false" is off. Off is for while the provider can't send yet: the app then
// queues and sends no email at all, sign-up needs no code, and the SMTP
// settings are ignored (docs/OPERATIONS.md, Email off).
func EnabledFromEnv() (bool, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MAIL_ENABLED"))) {
	case "", "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New(`MAIL_ENABLED must be "true" (the default) or "false"`)
}

// ConfigFromEnv reads SMTP_HOST, SMTP_PORT (587 by default), SMTP_USERNAME,
// SMTP_PASSWORD, SMTP_TLS ("starttls" by default, or "none"), MAIL_FROM and
// MAIL_REPLY_TO. Without SMTP_HOST it returns nil: emails then wait in the
// outbox, and expire there.
func ConfigFromEnv() (*Config, error) {
	return smtpFromEnv("SMTP_")
}

// FallbackConfigFromEnv reads the second provider: SMTP_FALLBACK_HOST,
// _PORT, _USERNAME, _PASSWORD and _TLS, read like the SMTP_ ones, with the
// same MAIL_FROM and MAIL_REPLY_TO. An email the first provider refuses goes
// out through this one at once, such as when its monthly limit is used up.
// Without SMTP_FALLBACK_HOST it returns nil: there is only the first.
func FallbackConfigFromEnv() (*Config, error) {
	c, err := smtpFromEnv("SMTP_FALLBACK_")
	if err != nil || c == nil {
		return c, err
	}
	if strings.TrimSpace(os.Getenv("SMTP_HOST")) == "" {
		return nil, errors.New("SMTP_FALLBACK_HOST is set but SMTP_HOST is not: set the first provider in SMTP_HOST")
	}
	return c, nil
}

// smtpFromEnv reads one provider's settings, whose names start with prefix.
func smtpFromEnv(prefix string) (*Config, error) {
	host := strings.TrimSpace(os.Getenv(prefix + "HOST"))
	if host == "" {
		return nil, nil
	}
	c := &Config{Host: host, Port: 587, Username: os.Getenv(prefix + "USERNAME"), Password: os.Getenv(prefix + "PASSWORD"), StartTLS: true}
	if value := os.Getenv(prefix + "PORT"); value != "" {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New(prefix + "PORT must be a port number, such as 587")
		}
		c.Port = port
	}
	switch strings.ToLower(os.Getenv(prefix + "TLS")) {
	case "", "starttls":
	case "none":
		// Only a mail catcher next to the app: without TLS a reset link would
		// cross the network as it is. Never with a password either.
		if !localCatcher[strings.ToLower(host)] {
			return nil, errors.New(prefix + "TLS=none is only for a mail catcher on this machine (" + prefix + "HOST mailpit or localhost)")
		}
		if c.Username != "" || c.Password != "" {
			return nil, errors.New(prefix + "TLS=none is only for a mail catcher such as Mailpit: leave " + prefix + "USERNAME and " + prefix + "PASSWORD empty, or use STARTTLS")
		}
		c.StartTLS = false
	default:
		return nil, errors.New(prefix + `TLS must be "starttls" (the default) or "none"`)
	}
	if (c.Username == "") != (c.Password == "") {
		return nil, errors.New("set both " + prefix + "USERNAME and " + prefix + "PASSWORD, or neither")
	}
	from, err := netmail.ParseAddress(os.Getenv("MAIL_FROM"))
	if err != nil {
		return nil, fmt.Errorf("MAIL_FROM must be an address such as Marktplaats Monitor <noreply@example.com>: %w", err)
	}
	c.From = from
	if value := os.Getenv("MAIL_REPLY_TO"); value != "" {
		if c.ReplyTo, err = netmail.ParseAddress(value); err != nil {
			return nil, fmt.Errorf("MAIL_REPLY_TO must be an email address: %w", err)
		}
	}
	return c, nil
}

// ContactFromEnv reads CONTACT_EMAIL: the site's own address, where messages
// from the question form on the homepage go, such as contact@example.com.
// Just the address, without a name. "" when it isn't set: the form then
// answers that email is off.
func ContactFromEnv() (string, error) {
	value := strings.TrimSpace(os.Getenv("CONTACT_EMAIL"))
	if value == "" {
		return "", nil
	}
	if !PlainAddress(value) {
		return "", errors.New("CONTACT_EMAIL must be just an email address, such as contact@example.com")
	}
	return value, nil
}

// localCatcher are the hosts SMTP_TLS=none may send to: Mailpit in the dev
// profile, or one on this machine.
var localCatcher = map[string]bool{"mailpit": true, "localhost": true, "127.0.0.1": true, "::1": true}

// domain is the part of the sender's address after @: the name the client
// greets the server with, and the right side of each Message-ID.
func (c *Config) domain() string {
	_, domain, _ := strings.Cut(c.From.Address, "@")
	return domain
}
