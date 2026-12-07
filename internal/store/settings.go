package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/config"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/secrets"
)

var ErrConflict = i18n.E("watch.conflict")

// SaveSettings saves cfg as the watch's settings at revision and returns the
// new revision. Alerts need a chat of the watch's account. The check and the save
// hold the same Postgres lock as an unlink, so no web copy turns alerts on while
// another one unlinks.
func (s *Store) SaveSettings(cfg config.Config, revision int64) (int64, error) {
	if err := cfg.Validate(); err != nil {
		return revision, err
	}
	columns, err := columnsFor(cfg)
	if err != nil {
		return revision, err
	}
	ctx := context.Background()
	err = s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if cfg.Notifications.Enabled {
			ready, err := q.WatchHasAlertChat(ctx, s.WatchID)
			if err != nil {
				return err
			}
			if !ready {
				return ErrNoTelegramChat
			}
		}
		n, err := q.UpdateWatchSettings(ctx, columns.update(s.WatchID, revision))
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		// Changing a ceiling updates the local shortlist, without sending old alerts
		if err = q.CancelWatchDrafts(ctx, db.CancelWatchDraftsParams{WatchID: s.WatchID, Reason: "Product settings changed"}); err != nil {
			return err
		}
		// or advancing the discovery cursor. The rules are the ones that hold,
		// whatever the browser sent.
		if cfg, err = withDealRules(ctx, q, cfg); err != nil {
			return err
		}
		_, err = s.saveAssessedDeals(ctx, q, cfg, time.Now())
		return err
	})
	if err != nil {
		return revision, err
	}
	return revision + 1, nil
}

// The states of the shared bot's token.
const (
	TokenNone  = "none"
	TokenSaved = "saved"
	// A token is stored, but this server has no key that opens it. An admin has to
	// paste it again; until then alerts wait in the queue.
	TokenUnreadable = "unreadable"
)

// Credentials is the token of the shared bot.
type Credentials struct {
	Token string
	State string
}

// Credentials returns the saved token.
func (s *Store) Credentials() (Credentials, error) {
	sealed, err := s.Queries.TelegramBotToken(context.Background())
	if errors.Is(err, pgx.ErrNoRows) {
		return Credentials{State: TokenNone}, nil
	}
	if err != nil {
		return Credentials{State: TokenNone}, err
	}
	if sealed == nil {
		return Credentials{State: TokenNone}, nil
	}
	token, err := s.Keys.Open(PlaceTelegramToken, sealed)
	if errors.Is(err, secrets.ErrNoKey) {
		return Credentials{State: TokenNone}, err
	}
	if err != nil {
		return Credentials{State: TokenUnreadable}, nil
	}
	return Credentials{string(token), TokenSaved}, nil
}

// TelegramInfo is what a page knows about Telegram. Ready says the account has a
// chat that alerts can go to. The rest is the shared bot, which only admins see.
type TelegramInfo struct {
	// Ready: alerts can go somewhere, a chat or email (#33). Chat and Email
	// say which.
	Ready           bool   `json:"ready"`
	Chat            bool   `json:"chat"`
	Email           bool   `json:"email"`
	TokenConfigured bool   `json:"token_configured"`
	TokenState      string `json:"token_state"`
	Bot             string `json:"bot"`
	LinkedChats     int64  `json:"linked_chats"`
	BlockedChats    int64  `json:"blocked_chats"`
}

// TelegramInfoFor returns what account may see of Telegram.
func (s *Store) TelegramInfoFor(ctx context.Context, account Account) (TelegramInfo, error) {
	ways, err := s.Queries.UserAlertSettings(ctx, account.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return TelegramInfo{}, err
	}
	info := TelegramInfo{Ready: ways.HasChat || ways.AlertEmail, Chat: ways.HasChat, Email: ways.AlertEmail}
	if !account.Admin() {
		return info, nil
	}
	creds, err := s.Credentials()
	if err != nil {
		return TelegramInfo{}, err
	}
	state, err := s.Queries.TelegramUpdateState(ctx)
	if err != nil {
		return TelegramInfo{}, err
	}
	chats, err := s.Queries.CountTelegramChats(ctx)
	if err != nil {
		return TelegramInfo{}, err
	}
	info.TokenConfigured, info.TokenState, info.Bot = creds.Token != "", creds.State, state.TelegramBotUsername
	info.LinkedChats, info.BlockedChats = chats.Linked, chats.Blocked
	return info, nil
}
