package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/secrets"
)

const (
	testBotToken = "123:TEST_BOT_TOKEN_abcdef"
	testAPIKey   = "sk-proj-TEST_API_KEY_abcdef1234"
)

// withKeys is the same store on a server with other keys.
func withKeys(t *testing.T, s *Store, current, previous string) *Store {
	t.Helper()
	var old []byte
	if previous != "" {
		old = bytes.Repeat([]byte(previous), 32)
	}
	keys, err := secrets.New(bytes.Repeat([]byte(current), 32), old)
	if err != nil {
		t.Fatal(err)
	}
	copy := *s
	copy.Keys = keys
	return &copy
}

func saveAllSecrets(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.SaveTelegramToken(t.Context(), testBotToken, notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAIKey(t.Context(), testAPIKey, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// findInDatabase returns the columns of any table that hold text, in any type.
func findInDatabase(t *testing.T, s *Store, text string) []string {
	t.Helper()
	rows, err := s.DB.Query(t.Context(), `SELECT table_name, column_name, data_type FROM information_schema.columns WHERE table_schema = 'public'`)
	if err != nil {
		t.Fatal(err)
	}
	type column struct{ table, name, kind string }
	columns, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (column, error) {
		var c column
		return c, row.Scan(&c.table, &c.name, &c.kind)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(columns) < 50 {
		t.Fatalf("only %d columns: the search would prove nothing", len(columns))
	}
	var found []string
	for _, c := range columns {
		table, name := pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.name}.Sanitize()
		// bytea as text is hex, so it is searched as bytes.
		query := fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s::text LIKE '%%' || $1 || '%%'`, table, name)
		var arg any = text
		if c.kind == "bytea" {
			query, arg = fmt.Sprintf(`SELECT count(*) FROM %s WHERE position($1::bytea IN %s) > 0`, table, name), []byte(text)
		}
		var n int
		if err := s.DB.QueryRow(t.Context(), query, arg).Scan(&n); err != nil {
			t.Fatalf("%s.%s: %v", c.table, c.name, err)
		}
		if n > 0 {
			found = append(found, c.table+"."+c.name)
		}
	}
	return found
}

func TestSavedSecretsLeaveNoTraceInTheDatabase(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	for _, secret := range []string{testBotToken, testAPIKey, "TEST_API_KEY"} {
		if found := findInDatabase(t, s, secret); len(found) != 0 {
			t.Errorf("%s is readable in %v", secret, found)
		}
	}
	// The search itself works: the same token in plain text is found.
	if _, err := s.DB.Exec(t.Context(), `UPDATE telegram_credentials SET chat_id = $1`, testBotToken); err != nil {
		t.Fatal(err)
	}
	if found := findInDatabase(t, s, testBotToken); len(found) != 1 || found[0] != "telegram_credentials.chat_id" {
		t.Fatalf("the search found %v", found)
	}
}

func TestSavedSecretsOpenAgain(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	creds, err := s.Credentials()
	if err != nil || creds.Token != testBotToken || creds.State != TokenSaved {
		t.Fatalf("Credentials = %+v, %v", creds, err)
	}
	key, err := s.AIKey(t.Context())
	if err != nil || key != testAPIKey {
		t.Fatalf("AIKey = %q, %v", key, err)
	}
	// Only the last 4 characters are kept in the open, for the card.
	if state, hint, err := s.AIKeyState(t.Context()); err != nil || state != AIKeySaved || hint != "1234" {
		t.Fatalf("AIKeyState = %q, %q, %v", state, hint, err)
	}
	if err := s.DeleteAIKey(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AIKey(t.Context()); !errors.Is(err, ai.ErrNoKey) {
		t.Fatalf("after deleting: %v", err)
	}
	if state, _, err := s.AIKeyState(t.Context()); err != nil || state != AIKeyNone {
		t.Fatalf("after deleting: %q, %v", state, err)
	}
}

// logLines captures what the app logs during a test.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) Enabled(context.Context, slog.Level) bool { return true }
func (l *logLines) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, r.Message)
	return nil
}
func (l *logLines) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logLines) WithGroup(string) slog.Handler      { return l }
func (l *logLines) count(text string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, line := range l.lines {
		if strings.Contains(line, text) {
			n++
		}
	}
	return n
}

func captureLogs(t *testing.T) *logLines {
	t.Helper()
	logs := &logLines{}
	before := slog.Default()
	slog.SetDefault(slog.New(logs))
	t.Cleanup(func() { slog.SetDefault(before) })
	return logs
}

func TestAValueSealedWithAnotherKeyIsUnreadable(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO marktplaats_account (account_id, name, secret, expires_at) VALUES ('1', 'n', $1, now())`, []byte("from before the app key")); err != nil {
		t.Fatal(err)
	}
	other := withKeys(t, s, "o", "")
	logs := captureLogs(t)

	// The app still starts, and says what it can't read.
	if err := other.CheckStoredSecrets(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := s.Keys.CurrentID()
	for _, line := range []string{
		"sealed with an unknown key (" + id + "): " + PlaceTelegramToken,
		"sealed with an unknown key (" + id + "): " + PlaceAIKey,
		"sealed with an unknown key: " + PlaceMarktplaatsTokens,
	} {
		if logs.count(line) != 1 {
			t.Errorf("no %q in %v", line, logs.lines)
		}
	}

	creds, err := other.Credentials()
	if err != nil || creds.Token != "" || creds.State != TokenUnreadable {
		t.Fatalf("Credentials = %+v, %v", creds, err)
	}
	admin := Account{ID: mustAccount(t, s, "admin@example.com"), Role: RoleAdmin}
	info, err := other.TelegramInfoFor(t.Context(), admin)
	if err != nil || info.TokenConfigured || info.TokenState != TokenUnreadable {
		t.Fatalf("TelegramInfoFor = %+v, %v", info, err)
	}
	// Linking waits too: nobody reads what the bot gets.
	user := mustAccount(t, s, "ann@example.com")
	link, err := other.TelegramLink(t.Context(), user)
	if err != nil || link.State != TelegramNotLinked || link.Bot != "" {
		t.Fatalf("TelegramLink = %+v, %v", link, err)
	}
	if link, err = s.TelegramLink(t.Context(), user); err != nil || link.Bot != "TestBot" {
		t.Fatalf("with the right key: %+v, %v", link, err)
	}

	// The AI key counts as missing, and the card can say why.
	if _, err := other.AIKey(t.Context()); !errors.Is(err, ai.ErrKeyUnreadable) {
		t.Fatalf("AIKey: %v", err)
	}
	if state, hint, err := other.AIKeyState(t.Context()); err != nil || state != AIKeyUnreadable || hint != "1234" {
		t.Fatalf("AIKeyState = %q, %q, %v", state, hint, err)
	}
	if state, _, err := s.AIKeyState(t.Context()); err != nil || state != AIKeySaved {
		t.Fatalf("with the right key: %q, %v", state, err)
	}

	// Pasting the token again works, and needs no old key.
	if _, err := other.SaveTelegramToken(t.Context(), testBotToken, notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if creds, err = other.Credentials(); err != nil || creds.Token != testBotToken || creds.State != TokenSaved {
		t.Fatalf("after pasting: %+v, %v", creds, err)
	}
}

func TestChangedSealIsUnreadable(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	if _, err := s.DB.Exec(t.Context(), `UPDATE telegram_credentials SET bot_token_sealed = set_byte(bot_token_sealed, 20, get_byte(bot_token_sealed, 20) # 1)`); err != nil {
		t.Fatal(err)
	}
	creds, err := s.Credentials()
	if err != nil || creds.State != TokenUnreadable {
		t.Fatalf("Credentials = %+v, %v", creds, err)
	}
	// A sealed value moved to another place doesn't open either.
	var sealed []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT api_key_sealed FROM ai_credentials`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if err := s.Queries.SaveTelegramCredentials(t.Context(), sealed); err != nil {
		t.Fatal(err)
	}
	if creds, err = s.Credentials(); err != nil || creds.State != TokenUnreadable {
		t.Fatalf("moved: %+v, %v", creds, err)
	}
}

func resealedByPlace(t *testing.T, s *Store) map[string]Resealed {
	t.Helper()
	results, err := s.Reseal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Resealed{}
	for _, r := range results {
		out[r.Place] = r
	}
	if len(out) != len(storedSecrets) {
		t.Fatalf("Reseal listed %v", results)
	}
	return out
}

func TestResealMovesEveryValueToTheCurrentKey(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	oldID := s.Keys.CurrentID()
	secret, err := json.Marshal(map[string]string{"access_token": "mp"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.Keys.Seal(PlaceMarktplaatsTokens, secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO marktplaats_account (account_id, name, secret, expires_at) VALUES ('1', 'n', $1, now())`, sealed); err != nil {
		t.Fatal(err)
	}
	// The ChatGPT sign-in from before #32: unused here, but a rollback after the
	// key change must still open it.
	chatgpt := []byte(`{"access_token":"old-chatgpt-access"}`)
	sealedChatGPT, err := s.Keys.Seal(PlaceChatGPTTokens, chatgpt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(t.Context(), `INSERT INTO chatgpt_auth (tokens_sealed, account_id, expires_at) VALUES ($1, 'acc', now())`, sealedChatGPT); err != nil {
		t.Fatal(err)
	}

	changing := withKeys(t, s, "n", "t")
	results := resealedByPlace(t, changing)
	for _, place := range []string{PlaceTelegramToken, PlaceAIKey, PlaceMarktplaatsTokens, PlaceChatGPTTokens} {
		if r := results[place]; r.State != ResealDone || r.Was != oldID {
			t.Errorf("%s: %+v", place, r)
		}
	}
	// Only the new key is needed now.
	after := withKeys(t, s, "n", "")
	creds, err := after.Credentials()
	if err != nil || creds.Token != testBotToken {
		t.Fatalf("Credentials = %+v, %v", creds, err)
	}
	if key, err := after.AIKey(t.Context()); err != nil || key != testAPIKey {
		t.Fatalf("AIKey = %q, %v", key, err)
	}
	row, err := after.Queries.MarktplaatsAccount(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := after.Keys.Open(PlaceMarktplaatsTokens, row.Secret); err != nil || !bytes.Equal(plain, secret) {
		t.Fatalf("Marktplaats = %q, %v", plain, err)
	}
	var resealed []byte
	if err := after.DB.QueryRow(t.Context(), `SELECT tokens_sealed FROM chatgpt_auth`).Scan(&resealed); err != nil {
		t.Fatal(err)
	}
	if plain, err := after.Keys.Open(PlaceChatGPTTokens, resealed); err != nil || !bytes.Equal(plain, chatgpt) {
		t.Fatalf("ChatGPT = %q, %v", plain, err)
	}
	// Running it again changes nothing.
	for place, r := range resealedByPlace(t, after) {
		if r.State != ResealCurrent {
			t.Errorf("%s the second time: %+v", place, r)
		}
	}
}

func TestResealListsWhatItCannotOpenAndLeavesItAlone(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	var before []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT bot_token_sealed FROM telegram_credentials`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	other := withKeys(t, s, "o", "")
	results := resealedByPlace(t, other)
	if r := results[PlaceTelegramToken]; r.State != ResealUnreadable || r.Was != s.Keys.CurrentID() {
		t.Fatalf("%+v", r)
	}
	if results[PlaceMarktplaatsTokens].State != ResealNone {
		t.Fatalf("%+v", results[PlaceMarktplaatsTokens])
	}
	var after []byte
	if err := s.DB.QueryRow(t.Context(), `SELECT bot_token_sealed FROM telegram_credentials`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("reseal changed a value it couldn't open")
	}
}

// Without keys, reading a sealed value is an error: it isn't that the value doesn't
// open, so it must not look unreadable or signed out.
func TestNoKeysIsAnError(t *testing.T) {
	s := testStore(t)
	saveAllSecrets(t, s)
	none := *s
	none.Keys = nil
	if _, err := none.Credentials(); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("Credentials: %v", err)
	}
	if _, err := none.AIKey(t.Context()); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("AIKey: %v", err)
	}
	if _, _, err := none.AIKeyState(t.Context()); !errors.Is(err, secrets.ErrNoKey) {
		t.Fatalf("AIKeyState: %v", err)
	}
}

// The bot's name stays in app_state when its token goes, or was only ever in the
// environment. A new link needs the token too.
func TestANewLinkNeedsAToken(t *testing.T) {
	s := testStore(t)
	user := mustAccount(t, s, "ann@example.com")
	if _, err := s.SyncTelegramBot(t.Context(), notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	link, err := s.TelegramLink(t.Context(), user)
	if err != nil || link.State != TelegramNotLinked || link.Bot != "" {
		t.Fatalf("without a token: %+v, %v", link, err)
	}
	if _, err := s.SaveTelegramToken(t.Context(), testBotToken, notify.Bot{ID: 1, Username: "TestBot"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if link, err = s.TelegramLink(t.Context(), user); err != nil || link.Bot != "TestBot" {
		t.Fatalf("with a token: %+v, %v", link, err)
	}
}
