package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// Proving it's you again (#107). Someone who has a session for a while (a
// shared computer, a stolen cookie) must not be able to set up a way back in
// that outlives the owner's clean-up. So making an AI key, letting an app in
// with OAuth and the first password need proof from the last ReauthWindow: a
// sign-in (every new session counts), the password, or a code emailed to
// the account (for an account made with a code, which has no password).
//
// The codes belong to a session (reauth_codes), with their own limits, apart
// from the code sign-in's: the holder of another session can't use up,
// replace or guess away this one's, nor lock the owner's sign-in out. Ending
// the session ends its code.
const (
	ReauthWindow = 10 * time.Minute
	// A code works this long, for AccountCodeTries wrong tries.
	AccountCodeLifetime = 10 * time.Minute
	AccountCodeTries    = 5
	// A session gets at most this many codes an hour, a minute apart.
	AccountCodesPerHour = 3
	accountCodeGap      = time.Minute
)

var (
	// ErrReauthNeeded: the action needs proof it's the owner first.
	ErrReauthNeeded = i18n.E("account.reauth_needed")
	// ErrReauthCodeGone: no code is waiting, it expired, or it was used.
	ErrReauthCodeGone = i18n.E("account.reauth_code_gone")
)

// Reauth is what the page shows before an action that needs proof.
type Reauth struct {
	// FreshUntil is when this session's proof runs out; nil: there is none.
	FreshUntil *time.Time `json:"fresh_until"`
	// Password: the account has one to type; without, it gets a code.
	Password bool   `json:"password"`
	Email    string `json:"email"`
	// Mail: a code can be emailed. While email is off an account without a
	// password can't prove it until it signs in again (OPERATIONS.md).
	Mail bool `json:"mail"`
}

// ReauthState says whether session can do an action that needs proof, and
// how the account proves it.
func (s *Store) ReauthState(ctx context.Context, user string, session []byte, now time.Time) (Reauth, error) {
	u, err := s.Queries.UserByID(ctx, user)
	if err != nil {
		return Reauth{}, err
	}
	state := Reauth{Password: u.PasswordSet, Email: u.Email, Mail: !s.MailOff}
	at, err := s.Queries.SessionReauthAt(ctx, session)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reauth{}, ErrSessionEnded
	}
	if err != nil {
		return Reauth{}, err
	}
	if at != nil && at.Add(ReauthWindow).After(now) {
		until := at.Add(ReauthWindow)
		state.FreshUntil = &until
	}
	return state, nil
}

// requireReauth refuses an action unless session proved it's the owner in the
// last ReauthWindow. The caller holds the account's row (lockSession).
func requireReauth(ctx context.Context, q *db.Queries, session []byte, now time.Time) error {
	at, err := q.SessionReauthAt(ctx, session)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSessionEnded
	}
	if err != nil {
		return err
	}
	if at == nil || !at.Add(ReauthWindow).After(now) {
		return ErrReauthNeeded
	}
	return nil
}

// WithReauth runs fn in a transaction that holds the account's row, once
// session proved it's the owner in the last ReauthWindow; else it is
// ErrReauthNeeded and fn doesn't run. What fn makes can't race a clean-up:
// those hold the same row.
func (s *Store) WithReauth(ctx context.Context, user string, session []byte, now time.Time, fn func(q *db.Queries, account db.LockAccountRow) error) error {
	return s.InTx(ctx, func(q *db.Queries) error {
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		if err = requireReauth(ctx, q, session, now); err != nil {
			return err
		}
		return fn(q, account)
	})
}

// Reauthenticated marks session as proved now: the caller checked the
// password.
func (s *Store) Reauthenticated(ctx context.Context, user string, session []byte, now time.Time) error {
	return s.InTx(ctx, func(q *db.Queries) error {
		if _, err := lockSession(ctx, q, user, session, now); err != nil {
			return err
		}
		return q.SetSessionReauth(ctx, db.SetSessionReauthParams{ReauthAt: &now, TokenHash: session})
	})
}

// SendReauthCode emails the account a code that proves session is the
// owner's, replacing that session's code before. While email is off it is ErrMailOff.
func (s *Store) SendReauthCode(ctx context.Context, user string, session []byte, now time.Time) error {
	if s.MailOff {
		return ErrMailOff
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	salt, err := randomBytes(32)
	if err != nil {
		return err
	}
	codeHash, err := s.codeHash(salt, code)
	if err != nil {
		return err
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		sent, first := int32(1), now
		old, err := q.LockReauthCode(ctx, session)
		switch {
		case err == nil:
			if wait := old.LastSentAt.Add(accountCodeGap).Sub(now); wait > 0 {
				return ErrSignupResendWait{Seconds: int(wait.Seconds()) + 1}
			}
			if old.FirstSentAt.After(now.Add(-time.Hour)) {
				if old.Sent >= AccountCodesPerHour {
					return ErrSignupEmailLimit
				}
				sent, first = old.Sent+1, old.FirstSentAt
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if err := q.PutReauthCode(ctx, db.PutReauthCodeParams{TokenHash: session, CodeHash: codeHash, Salt: salt,
			Sent: sent, FirstSentAt: first, LastSentAt: now, ExpiresAt: now.Add(AccountCodeLifetime)}); err != nil {
			return err
		}
		message := mail.ReauthCode(parseLang(account.Language), code)
		return s.queueEmail(ctx, q, user, account.Email, mail.KindReauthCode, message, now, now.Add(AccountCodeLifetime))
	})
}

// ReauthWithCode checks the account's code and marks session as proved. A
// wrong one is ErrSignupCodeWrong, and the last wrong one ErrSignupUsedUp.
func (s *Store) ReauthWithCode(ctx context.Context, user string, session []byte, code string, now time.Time) error {
	var wrong error
	err := s.InTx(ctx, func(q *db.Queries) error {
		if _, err := lockSession(ctx, q, user, session, now); err != nil {
			return err
		}
		row, err := q.LockReauthCode(ctx, session)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrReauthCodeGone
		}
		if err != nil {
			return err
		}
		if !row.ExpiresAt.After(now) {
			return ErrReauthCodeGone
		}
		typed := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
		right, err := s.codeMatches(row.Salt, typed, row.CodeHash)
		if err != nil {
			return err
		}
		if !right {
			tries, err := q.WrongReauthCode(ctx, session)
			if err != nil {
				return err
			}
			// Kept: the try counts. The error goes out after the commit.
			if left := AccountCodeTries - int(tries); left > 0 {
				wrong = ErrSignupCodeWrong{TriesLeft: left}
				return nil
			}
			wrong = ErrSignupUsedUp
			return q.UseReauthCode(ctx, db.UseReauthCodeParams{TokenHash: session, Now: now})
		}
		if err := q.UseReauthCode(ctx, db.UseReauthCodeParams{TokenHash: session, Now: now}); err != nil {
			return err
		}
		return q.SetSessionReauth(ctx, db.SetSessionReauthParams{ReauthAt: &now, TokenHash: session})
	})
	if err != nil {
		return err
	}
	return wrong
}

// UnlinkedChat is a Telegram chat a clean-up unlinked, told after the commit
// (ChatUnlinked), so its owner sees it. ID 0: there was none.
type UnlinkedChat struct {
	ID    int64
	Email string
	Lang  i18n.Lang
}

// endAgentsAndChat ends the ways into an account that need no session (#107):
// its AI keys, the apps it let in, and its Telegram link and link codes. A
// stolen session could have set any of them up. The caller runs in
// WithWatchesLocked (Telegram turns alerts off) and holds the account's row.
// It returns the chat it unlinked, unless that chat blocked the bot.
func endAgentsAndChat(ctx context.Context, q *db.Queries, user string, now time.Time) (UnlinkedChat, error) {
	if err := q.DeleteUserAgentAccess(ctx, user); err != nil {
		return UnlinkedChat{}, err
	}
	if err := q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UserID: user, UsedAt: &now}); err != nil {
		return UnlinkedChat{}, err
	}
	chat, err := q.TelegramChatOfUser(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return UnlinkedChat{}, nil
	}
	if err != nil {
		return UnlinkedChat{}, err
	}
	if err = unlinkTelegram(ctx, q, user, now); err != nil {
		return UnlinkedChat{}, err
	}
	if chat.BlockedAt != nil {
		return UnlinkedChat{}, nil
	}
	account, err := q.TelegramAccount(ctx, user)
	if err != nil {
		return UnlinkedChat{}, err
	}
	return UnlinkedChat{ID: chat.ChatID, Email: account.Email, Lang: parseLang(account.Language)}, nil
}

// tellUnlinked tells chat it was unlinked, after the commit. Best effort.
func (s *Store) tellUnlinked(ctx context.Context, chat UnlinkedChat) {
	if chat.ID != 0 && s.ChatUnlinked != nil {
		go s.ChatUnlinked(context.WithoutCancel(ctx), chat)
	}
}
