package main

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

func TestResetPasswordCommand(t *testing.T) {
	pool := testkit.Postgres(t)
	t.Setenv("DATABASE_URL", pool.Config().ConnString())
	ctx := context.Background()
	now := time.Now()
	run := func(email string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := resetPassword(ctx, &out, email, false, now)
		return out.String(), err
	}
	t.Setenv("APP_URL", "")
	if _, err := run(testkit.AdminEmail); err == nil || !strings.Contains(err.Error(), "APP_URL") {
		t.Fatalf("without APP_URL: %v", err)
	}
	t.Setenv("APP_URL", "https://monitor.example/")
	if _, err := run("nobody@example.com"); !errors.Is(err, store.ErrNoAccount) {
		t.Fatalf("an unknown email: %v", err)
	}
	// It works for an admin, whom the form never sends a link.
	admin := testkit.Admin(t, pool)
	out, err := run(testkit.AdminEmail)
	if err != nil || !strings.Contains(out, "Reset link for "+testkit.AdminEmail+" (admin)") || !strings.Contains(out, "Nothing was emailed") {
		t.Fatalf("%q, %v", out, err)
	}
	match := regexp.MustCompile(`https://monitor\.example/nieuw-wachtwoord#t=([0-9a-f]{64})\n`).FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("no link on APP_URL in %q", out)
	}
	s, err := store.OpenStore(ctx, pool, nil, "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	password, _ := store.HashNewPassword("new password 456")
	if user, _, err := s.ConfirmReset(ctx, match[1], password, "https://monitor.example", now); err != nil || user != admin {
		t.Fatalf("the printed link: %q %v", user, err)
	}
	if _, _, err := s.ConfirmReset(ctx, match[1], password, "https://monitor.example", now); !errors.Is(err, store.ErrResetLinkInvalid) {
		t.Fatalf("the printed link a second time: %v", err)
	}
}

// While email is off the command works the same, and says that choosing the
// password emails nobody; the web app then queues nothing. A MAIL_ENABLED it
// doesn't know stops it.
func TestResetPasswordCommandWithMailOff(t *testing.T) {
	pool := testkit.Postgres(t)
	t.Setenv("DATABASE_URL", pool.Config().ConnString())
	t.Setenv("APP_URL", "https://monitor.example")
	ctx, now := context.Background(), time.Now()
	admin := testkit.Admin(t, pool)
	t.Setenv("MAIL_ENABLED", "maybe")
	var out bytes.Buffer
	if err := resetPassword(ctx, &out, testkit.AdminEmail, false, now); err == nil || !strings.Contains(err.Error(), "MAIL_ENABLED") || out.Len() != 0 {
		t.Fatalf("MAIL_ENABLED=maybe: %q %v", out.String(), err)
	}
	t.Setenv("MAIL_ENABLED", "false")
	if err := resetPassword(ctx, &out, testkit.AdminEmail, false, now); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "Nothing was emailed") || !strings.Contains(text, "Email is off (MAIL_ENABLED=false), so nobody is emailed") || strings.Contains(text, "emails it that") {
		t.Fatalf("%q", text)
	}
	match := regexp.MustCompile(`#t=([0-9a-f]{64})\n`).FindStringSubmatch(out.String())
	if match == nil {
		t.Fatalf("no link in %q", out.String())
	}
	s, err := store.OpenStore(ctx, pool, nil, "", testkit.Keys(t))
	if err != nil {
		t.Fatal(err)
	}
	s.MailOff = true
	password, _ := store.HashNewPassword("new password 456")
	if user, _, err := s.ConfirmReset(ctx, match[1], password, "https://monitor.example", now); err != nil || user != admin {
		t.Fatalf("the printed link: %q %v", user, err)
	}
	var emails int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails`).Scan(&emails); err != nil || emails != 0 {
		t.Fatalf("%d emails, %v", emails, err)
	}
}
