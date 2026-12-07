package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/secrets"
)

// Where each stored secret lives. A sealed value only opens for its own place, so
// these stay the same when a column changes.
const (
	PlaceTelegramToken = "telegram_credentials.bot_token"
	PlaceAIKey         = "ai_credentials.api_key"
	// The scrapers' copy, sealed with their own key (#137), not the app key, so
	// reseal leaves it alone: the app writes it again at every start.
	PlaceAIKeyScraper = "ai_credentials.api_key_scraper"
	// The ChatGPT sign-in from before #32. Only reseal still touches it, so a
	// rollback after a key change can open it; it goes with its table.
	PlaceChatGPTTokens     = "chatgpt_auth.tokens"
	PlaceMarktplaatsTokens = "marktplaats_account.secret"
)

// storedSecret is one secret in the database.
type storedSecret struct {
	place string
	name  string // For errors.
	// read locks the row and returns the sealed value, nil when there is none.
	read func(ctx context.Context, q *db.Queries) ([]byte, error)
	// write stores a sealed value.
	write func(q *db.Queries, ctx context.Context, sealed []byte) error
}

var storedSecrets = []storedSecret{
	{
		place: PlaceTelegramToken, name: "the Telegram bot token",
		read: func(ctx context.Context, q *db.Queries) ([]byte, error) {
			return ignoreNoRows(q.TelegramBotTokenForUpdate(ctx))
		},
		write: (*db.Queries).SaveTelegramCredentials,
	},
	{
		place: PlaceChatGPTTokens, name: "the old ChatGPT sign-in",
		read: func(ctx context.Context, q *db.Queries) ([]byte, error) {
			return ignoreNoRows(q.ChatGPTTokensSealedForUpdate(ctx))
		},
		write: (*db.Queries).SetChatGPTTokensSealed,
	},
	{
		place: PlaceAIKey, name: "the OpenAI API key",
		read: func(ctx context.Context, q *db.Queries) ([]byte, error) {
			return ignoreNoRows(q.AIKeyForUpdate(ctx))
		},
		write: (*db.Queries).SetAIKeySealed,
	},
	{
		place: PlaceMarktplaatsTokens, name: "the Marktplaats tokens",
		read: func(ctx context.Context, q *db.Queries) ([]byte, error) {
			row, err := q.MarktplaatsAccountForUpdate(ctx)
			return ignoreNoRows(row.Secret, err)
		},
		write: (*db.Queries).SetMarktplaatsSecret,
	},
}

func ignoreNoRows(sealed []byte, err error) ([]byte, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return sealed, err
}

// CheckStoredSecrets runs when the web app starts. What was sealed with a key
// this server doesn't have goes to the log and stops nothing: the Connections
// page shows it, and an admin pastes the value again.
func (s *Store) CheckStoredSecrets(ctx context.Context) error {
	for _, secret := range storedSecrets {
		sealed, err := secret.read(ctx, s.Queries)
		if err != nil {
			return fmt.Errorf("read %s: %w", secret.name, err)
		}
		if sealed == nil {
			continue
		}
		if _, err := s.Keys.Open(secret.place, sealed); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return err
			}
			slog.Error(openFailure(err, sealed) + ": " + secret.place)
		}
	}
	return s.checkSessions(ctx)
}

// openFailure says why a value doesn't open, without showing it.
func openFailure(err error, sealed []byte) string {
	if id := secrets.KeyID(sealed); id != "" && errors.Is(err, secrets.ErrUnknownKey) {
		return fmt.Sprintf("%v (%s)", err, id)
	}
	return err.Error()
}

// What Reseal did with a stored secret.
const (
	ResealNone       = "none"
	ResealCurrent    = "current"
	ResealDone       = "resealed"
	ResealUnreadable = "unreadable"
)

// Resealed is what happened to one stored secret. Was is the ID of the key that
// sealed it, "" for a value that isn't sealed with any app key.
type Resealed struct {
	Place string
	State string
	Was   string
}

// Reseal seals every stored secret with the current key, after a change of keys.
// A value it can't open is listed and left alone, never deleted.
func (s *Store) Reseal(ctx context.Context) ([]Resealed, error) {
	out := make([]Resealed, 0, len(storedSecrets))
	for _, secret := range storedSecrets {
		r := Resealed{Place: secret.place, State: ResealNone}
		err := s.InTx(ctx, func(q *db.Queries) error {
			sealed, err := secret.read(ctx, q)
			if err != nil || sealed == nil {
				return err
			}
			r.Was = secrets.KeyID(sealed)
			plain, err := s.Keys.Open(secret.place, sealed)
			if errors.Is(err, secrets.ErrNoKey) {
				return err
			}
			if err != nil {
				r.State = ResealUnreadable
				return nil
			}
			if r.Was == s.Keys.CurrentID() {
				r.State = ResealCurrent
				return nil
			}
			fresh, err := s.Keys.Seal(secret.place, plain)
			if err != nil {
				return err
			}
			r.State = ResealDone
			return secret.write(q, ctx, fresh)
		})
		if err != nil {
			return nil, fmt.Errorf("reseal %s: %w", secret.name, err)
		}
		out = append(out, r)
	}
	sessions, err := s.resealSessions(ctx)
	if err != nil {
		return nil, err
	}
	return append(out, sessions...), nil
}
