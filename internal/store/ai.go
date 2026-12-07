package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/ai"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/secrets"
)

// The state of the saved OpenAI API key, for the card.
const (
	AIKeyNone       = "none"
	AIKeySaved      = "saved"
	AIKeyUnreadable = "unreadable" // saved with an app key this server doesn't have
)

// AIKey opens the saved API key. It returns ai.ErrNoKey without one, and
// ai.ErrKeyUnreadable when it doesn't open with this server's app key: an
// admin then pastes it again.
func (s *Store) AIKey(ctx context.Context) (string, error) {
	row, err := s.Queries.AIKey(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ai.ErrNoKey
	}
	if err != nil {
		return "", err
	}
	plain, err := s.Keys.Open(PlaceAIKey, row.ApiKeySealed)
	if errors.Is(err, secrets.ErrNoKey) {
		return "", err
	}
	if err != nil {
		return "", ai.ErrKeyUnreadable
	}
	return string(plain), nil
}

// AIKeyState says whether a key is saved and opens, with its last 4
// characters.
func (s *Store) AIKeyState(ctx context.Context) (state, hint string, err error) {
	row, err := s.Queries.AIKey(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return AIKeyNone, "", nil
	}
	if err != nil {
		return "", "", err
	}
	_, err = s.Keys.Open(PlaceAIKey, row.ApiKeySealed)
	if errors.Is(err, secrets.ErrNoKey) {
		return "", "", err
	}
	if err != nil {
		return AIKeyUnreadable, row.KeyHint, nil
	}
	return AIKeySaved, row.KeyHint, nil
}

// SaveAIKey seals and saves the key, and the scrapers' copy of it. Check it with
// OpenAI first.
func (s *Store) SaveAIKey(ctx context.Context, key string, now time.Time) error {
	sealed, err := s.Keys.Seal(PlaceAIKey, []byte(key))
	if err != nil {
		return err
	}
	copied, err := s.sealForScrapers(key)
	if err != nil {
		return err
	}
	// The last 4 characters, and only of a key long enough to keep the rest
	// secret.
	hint := ""
	if len(key) >= 16 {
		hint = key[len(key)-4:]
	}
	return s.Queries.SaveAIKey(ctx, db.SaveAIKeyParams{ApiKeySealed: sealed, ApiKeyScraperSealed: copied, KeyHint: hint, SavedAt: now})
}

// sealForScrapers seals the scrapers' copy of key, or gives nil without their
// key: the next start of the app writes it then.
func (s *Store) sealForScrapers(key string) ([]byte, error) {
	if s.ScraperKey == nil {
		return nil, nil
	}
	return s.ScraperKey.Seal(PlaceAIKeyScraper, []byte(key))
}

// SyncScraperAIKey writes the scrapers' copy of the key again when it doesn't
// open to the same key (#137): after a rollback that saved a new key without
// it, a new scraper key, or a key saved before the copy existed. It reports
// whether it wrote. A key the app can't open stays as it is, and so does its
// copy: an admin pastes it again.
func (s *Store) SyncScraperAIKey(ctx context.Context) (bool, error) {
	if s.ScraperKey == nil {
		return false, errors.New("the scrapers' key is not set")
	}
	wrote := false
	err := s.InTx(ctx, func(q *db.Queries) error {
		row, err := q.AIKeysForUpdate(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		plain, err := s.Keys.Open(PlaceAIKey, row.ApiKeySealed)
		if err != nil {
			return nil
		}
		if row.ApiKeyScraperSealed != nil {
			if copied, err := s.ScraperKey.Open(PlaceAIKeyScraper, row.ApiKeyScraperSealed); err == nil && string(copied) == string(plain) {
				return nil
			}
		}
		sealed, err := s.ScraperKey.Seal(PlaceAIKeyScraper, plain)
		if err != nil {
			return err
		}
		wrote = true
		return q.SetAIKeyScraperSealed(ctx, sealed)
	})
	return wrote && err == nil, err
}

// ScraperAIKey opens the scrapers' copy of the key with their own key (#137),
// the only key a scraper holds. Like AIKey, it returns ai.ErrNoKey without a
// key (or without the scrapers' key) and ai.ErrKeyUnreadable when the copy
// doesn't open. A copy that is out of date the app writes again at its start.
func (s *Store) ScraperAIKey(ctx context.Context) (string, error) {
	if s.ScraperKey == nil {
		return "", ai.ErrNoKey
	}
	sealed, err := s.Queries.ScraperAIKey(ctx)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && sealed == nil) {
		return "", ai.ErrNoKey
	}
	if err != nil {
		return "", err
	}
	plain, err := s.ScraperKey.Open(PlaceAIKeyScraper, sealed)
	if err != nil {
		return "", ai.ErrKeyUnreadable
	}
	return string(plain), nil
}

// ScraperJudgeStore is the store as a scraper's AI check uses it: the API key
// comes from the scrapers' copy (#137), also when the client reads it again.
type ScraperJudgeStore struct{ *Store }

func (s ScraperJudgeStore) AIKey(ctx context.Context) (string, error) {
	return s.ScraperAIKey(ctx)
}

func (s *Store) DeleteAIKey(ctx context.Context) error {
	return s.Queries.DeleteAIKey(ctx)
}

func (s *Store) ReserveAI(ctx context.Context, purpose string, day time.Time, amount, budget int64) (bool, error) {
	n, err := s.Queries.ReserveAI(ctx, db.ReserveAIParams{Purpose: purpose, Day: day, Amount: amount, Budget: budget})
	return n == 1, err
}

func (s *Store) SettleAI(ctx context.Context, u ai.Settlement) error {
	return s.Queries.SettleAI(ctx, db.SettleAIParams{Purpose: u.Purpose, Day: u.Day, Reserved: u.Reserved, Cost: u.Cost,
		Calls: u.Calls, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens})
}

func (s *Store) AIUsage(ctx context.Context, purpose string, first, last time.Time) (ai.Usage, error) {
	row, err := s.Queries.AIUsage(ctx, db.AIUsageParams{Purpose: purpose, First: first, Last: last})
	return ai.Usage{Calls: row.Calls, InputTokens: row.InputTokens, OutputTokens: row.OutputTokens,
		Cost: row.CostMicroUsd, Reserved: row.ReservedMicroUsd}, err
}

// AIPause returns until when AI checks are paused (zero for not) and why the
// last one failed, as a note.
func (s *Store) AIPause(ctx context.Context) (time.Time, string, error) {
	until, _, note, err := s.AIPauseInfo(ctx)
	return until, note, err
}

// AIPauseInfo is AIPause with the pause's reason: budget, spend_limit,
// bad_key or error ("" without a pause).
func (s *Store) AIPauseInfo(ctx context.Context) (until time.Time, reason, note string, err error) {
	row, err := s.Queries.AIPause(ctx)
	if err != nil {
		return time.Time{}, "", "", err
	}
	if row.OpenaiPausedUntil != nil {
		until = *row.OpenaiPausedUntil
	}
	return until, row.OpenaiPauseReason, row.OpenaiLastError, nil
}

// PauseAI pauses the AI checks until until, unless they're paused longer
// already (see the query for which pause gives way to which). now is the
// caller's clock. reason is kept as a note; an OpenAI error carries no message.
func (s *Store) PauseAI(ctx context.Context, now, until time.Time, reason error) error {
	return s.Queries.PauseAI(ctx, db.PauseAIParams{PausedUntil: &until, Now: now, Reason: PauseReason(reason), LastError: NoteOf(reason)})
}

func (s *Store) ClearAIPause(ctx context.Context, now time.Time) error {
	return s.Queries.ClearAIPause(ctx, &now)
}

func (s *Store) ResumeAI(ctx context.Context) error {
	return s.Queries.ResumeAI(ctx)
}

func (s *Store) EndBudgetPause(ctx context.Context) error {
	return s.Queries.EndBudgetPause(ctx)
}

// AIModel returns the model an admin chose for the AI check, or "" while there
// is no choice: then AI_MODEL applies.
func (s *Store) AIModel(ctx context.Context) (string, error) {
	return s.Queries.AIModel(ctx)
}

// SetAIModel stores the admin's choice; "" goes back to AI_MODEL. Check it
// with scam.ValidModel first.
func (s *Store) SetAIModel(ctx context.Context, model string) error {
	return s.Queries.SetAIModel(ctx, model)
}

// PauseReason sorts why the AI checks pause, for /metrics, the card and which
// pause may replace which: budget, spend_limit, bad_key, or error.
func PauseReason(err error) string {
	switch {
	case errors.Is(err, ai.ErrBudget):
		return "budget"
	case errors.Is(err, ai.ErrSpendLimit):
		return "spend_limit"
	case errors.Is(err, ai.ErrBadKey):
		return "bad_key"
	}
	return "error"
}

// AIPauseReason sorts a pause note the same way.
func AIPauseReason(note string) string {
	switch NoteCode(note) {
	case "ai.budget_used":
		return "budget"
	case "ai.spend_limit":
		return "spend_limit"
	case "ai.bad_key":
		return "bad_key"
	}
	return "error"
}
