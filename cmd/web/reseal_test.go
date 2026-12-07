package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/secrets"
	"marktplaats-monitor/internal/store"
	"marktplaats-monitor/internal/testkit"
)

func TestServeRefusesWithoutTheAppKey(t *testing.T) {
	for _, command := range []string{"serve", "scam-test"} {
		for name, key := range map[string]string{"no key": "", "too short": "dG9vIHNob3J0"} {
			t.Run(command+" with "+name, func(t *testing.T) {
				t.Setenv(secrets.EnvKey, key)
				t.Setenv(secrets.EnvPreviousKey, "")
				err := run([]string{command})
				if err == nil || !strings.Contains(err.Error(), "set APP_ENCRYPTION_KEY to 32 random bytes") {
					t.Fatalf("run = %v", err)
				}
			})
		}
	}
}

func TestResealCommand(t *testing.T) {
	pool := testkit.Postgres(t)
	t.Setenv("DATABASE_URL", pool.Config().ConnString())
	t.Setenv("MONGO_URL", "")
	oldKey, newKey := bytes.Repeat([]byte("o"), 32), bytes.Repeat([]byte("n"), 32)
	encode := base64.StdEncoding.EncodeToString
	ctx := context.Background()

	old, err := secrets.New(oldKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := secrets.New(newKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenStore(ctx, pool, nil, "", old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveTelegramToken(ctx, "123:SECRET", notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	resealed := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := reseal(ctx, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	t.Run("without a key it refuses", func(t *testing.T) {
		t.Setenv(secrets.EnvKey, "")
		if err := reseal(ctx, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), secrets.EnvKey) {
			t.Fatalf("reseal = %v", err)
		}
	})

	// Without the old key the value stays as it is, and the output says so.
	t.Setenv(secrets.EnvKey, encode(newKey))
	t.Setenv(secrets.EnvPreviousKey, "")
	out := resealed()
	for _, want := range []string{
		"Current key " + fresh.CurrentID() + ". Sealed again with it:",
		"telegram_credentials.bot_token   can't be opened (sealed with " + old.CurrentID() + "), left as it is",
		"ai_credentials.api_key" + strings.Repeat(" ", 11) + "none stored",
		"marktplaats_account.secret       none stored",
		"Paste what can't be opened again",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}

	// With it, the value moves, and the old key can go.
	t.Setenv(secrets.EnvPreviousKey, encode(oldKey))
	out = resealed()
	for _, want := range []string{
		"telegram_credentials.bot_token   was " + old.CurrentID(),
		"Nothing stored uses " + old.CurrentID() + " any more. Remove APP_ENCRYPTION_KEY_PREVIOUS and run docker compose up -d.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "123:SECRET") {
		t.Fatal("the output shows the token")
	}
	st.Keys = fresh
	creds, err := st.Credentials()
	if err != nil || creds.Token != "123:SECRET" {
		t.Fatalf("Credentials = %+v, %v", creds, err)
	}

	t.Setenv(secrets.EnvPreviousKey, "")
	if out = resealed(); !strings.Contains(out, "telegram_credentials.bot_token   already current") {
		t.Errorf("the second run:\n%s", out)
	}
}
