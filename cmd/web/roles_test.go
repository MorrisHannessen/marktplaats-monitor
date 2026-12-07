package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"marktplaats-monitor/internal/testkit"
)

// Most tests here need Postgres; see internal/testkit.
func TestMain(m *testing.M) {
	code := m.Run()
	testkit.DropTemplate()
	os.Exit(code)
}

func TestRoleCommands(t *testing.T) {
	pool := testkit.Postgres(t)
	t.Setenv("DATABASE_URL", pool.Config().ConnString())
	t.Setenv("MONGO_URL", "")
	ctx := context.Background()
	run := func(command, email string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := changeRole(ctx, &out, command, email)
		return out.String(), err
	}
	if _, err := run("make-admin", "nobody@example.com"); err == nil || !strings.Contains(err.Error(), "sign up first") {
		t.Fatalf("an unknown email: %v", err)
	}
	for _, email := range []string{"first@example.com", "second@example.com"} {
		if _, err := pool.Exec(ctx, `INSERT INTO users (email, salt, password_hash) VALUES ($1, '\x00', '\x00')`, email); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run("make-admin", "first@example.com")
	if err != nil || !strings.Contains(out, "first@example.com (signed up ") || !strings.Contains(out, "is now an admin") {
		t.Fatalf("%q, %v", out, err)
	}
	// The time says which zone it is in: this is how you check the account is yours.
	if zone := strings.Fields(out[strings.Index(out, "signed up"):strings.Index(out, ")")]); len(zone) != 7 {
		t.Fatalf("no zone in %q", out)
	}
	if out, err = run("make-admin", "first@example.com"); err != nil || !strings.Contains(out, "already an admin") {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err = run("remove-admin", "first@example.com"); err == nil || !strings.Contains(err.Error(), "last admin") {
		t.Fatalf("removed the last admin: %v", err)
	}
	if out, err = run("remove-admin", "second@example.com"); err != nil || !strings.Contains(out, "not an admin") {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err = run("make-admin", "second@example.com"); err != nil {
		t.Fatal(err)
	}
	if out, err = run("remove-admin", "first@example.com"); err != nil || !strings.Contains(out, "is now a normal user") {
		t.Fatalf("%q, %v", out, err)
	}
}

func TestRoleCommandsNeedOneEmail(t *testing.T) {
	for _, args := range [][]string{{"make-admin"}, {"remove-admin"}, {"make-admin", "a@example.com", "b@example.com"}} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "needs one email") {
			t.Errorf("%v: %v", args, err)
		}
	}
}
