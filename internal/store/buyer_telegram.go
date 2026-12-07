package store

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The AI buyer in Telegram (#79): who a chat is, stopping the buyer from the
// chat, and Zelf antwoorden. The sender (internal/monitor) reads and marks the
// messages with the queries of buyer_telegram.sql directly. What a Telegram
// update does is confirmed (the offset moves past it) in the same
// transaction, so a crash never makes it act twice.

var (
	// ErrBuyerOff: the AI buyer is off for the account: not an admin (until
	// the art. 50 decision), blocked, deleted, or not switched on (#83).
	ErrBuyerOff = i18n.E("buyer.off")
	// ErrBuyerRulesOff: the product's Koopregels are off.
	ErrBuyerRulesOff = i18n.E("buyer.rules_off")
)

// PendingAnswerLifetime is how long a chat that pressed Zelf antwoorden has
// to type its answer.
const PendingAnswerLifetime = 10 * time.Minute

// MayUseBuyer reports whether an account may use the AI buyer now.
func (s *Store) MayUseBuyer(ctx context.Context, account string) (bool, error) {
	allowed, err := s.Queries.BuyerAccountAllowed(ctx, account)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return allowed, err
}

// lockBuyerChat holds a chat that acts for an account (a press, an own
// answer) until the caller commits, while it is still linked to that account
// and doesn't block the bot: an unlink or a move waits, or this fails with
// ErrApprovalNotFound. Chat 0 is no chat (the dashboard, MCP).
func lockBuyerChat(ctx context.Context, q *db.Queries, chat int64, account string) error {
	if chat == 0 {
		return nil
	}
	_, err := q.LockBuyerChat(ctx, db.LockBuyerChatParams{ChatID: chat, UserID: account})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrApprovalNotFound
	}
	return err
}

// confirmUpdate moves the Telegram update offset past update (0: none), in
// the transaction of what the update did. It comes last, so the offset's row
// is held only briefly.
func confirmUpdate(ctx context.Context, q *db.Queries, update int64, now time.Time) error {
	if update <= 0 {
		return nil
	}
	return q.SetTelegramUpdateOffset(ctx, db.SetTelegramUpdateOffsetParams{UpdateOffset: update + 1, UpdatedAt: &now})
}

// ChatBuyer is the account a Telegram chat is linked to.
type ChatBuyer struct {
	Account  string
	Language i18n.Lang
	// Blocked: the chat blocked the bot.
	Blocked bool
	// RetryAt: Telegram asked to wait with this chat until then.
	RetryAt *time.Time
	// Buyer: the account may use the AI buyer.
	Buyer bool
}

// ChatAccount returns the account a chat is linked to; ok is false for a chat
// without one.
func (s *Store) ChatAccount(ctx context.Context, chat int64) (out ChatBuyer, ok bool, err error) {
	row, err := s.Queries.ChatAccount(ctx, chat)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	return ChatBuyer{Account: row.UserID, Language: parseLang(row.Language), Blocked: row.Blocked, RetryAt: row.RetryAt, Buyer: row.Buyer}, true, nil
}

// pause pauses a locked negotiation by hand, as PauseNegotiation does. It
// reports whether it was running.
func pause(ctx context.Context, q *db.Queries, n *db.Negotiation, now time.Time) (bool, error) {
	return pauseFor(ctx, q, n, PauseByUser, now)
}

// PauseForApproval pauses the negotiation of a question (the Pauzeer button)
// from chat, for the chat's own account only, while the question still asks:
// a press on an old message changes nothing, and a press again after the
// pause counts as done. Pausing works whether or not the account may use the
// buyer, as everywhere. The chat's pending own answer to the question ends,
// and update is confirmed, in the same transaction.
func (s *Store) PauseForApproval(ctx context.Context, chat, update int64, account, approval string, now time.Time) error {
	if !uuidPattern.MatchString(approval) || !uuidPattern.MatchString(account) {
		return ErrApprovalNotFound
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		// The account's row first, as an account delete takes them; whether it
		// may use the buyer doesn't matter for a pause.
		if _, err := q.BuyerAccountAllowed(ctx, account); errors.Is(err, pgx.ErrNoRows) {
			return ErrApprovalNotFound
		} else if err != nil {
			return err
		}
		if err := lockBuyerChat(ctx, q, chat, account); err != nil {
			return err
		}
		a, err := q.ApprovalOf(ctx, approval)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && a.UserID != account {
			return ErrApprovalNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.LockNegotiationOf(ctx, db.LockNegotiationOfParams{ID: a.NegotiationID, UserID: account})
		if err != nil {
			return err
		}
		// Read again under the lock: what closes a question holds it too.
		if a, err = q.ApprovalOf(ctx, approval); err != nil {
			return err
		}
		at, err := afterLock(ctx, q, now)
		if err != nil {
			return err
		}
		switch err := stillAsking(a.Status, a.ExpiresAt, at); {
		case errors.Is(err, ErrApprovalCancelled) && n.PausedAt != nil:
			// Paused already, by this press or another: done.
		case err != nil:
			return err
		default:
			if _, err := pause(ctx, q, &n, now); err != nil {
				return err
			}
		}
		if chat != 0 {
			if _, err := q.DeletePendingAnswerFor(ctx, db.DeletePendingAnswerForParams{ChatID: chat, ApprovalID: approval}); err != nil {
				return err
			}
		}
		return confirmUpdate(ctx, q, update, now)
	})
}

// stillAsking returns why a question can't be acted on any more, or nil.
func stillAsking(status string, expires, now time.Time) error {
	switch {
	case status == "answered":
		return ErrApprovalAnswered
	case status == "cancelled":
		return ErrApprovalCancelled
	case status != "open":
		return ErrApprovalSuperseded
	case !expires.After(now):
		return ErrApprovalExpired
	}
	return nil
}

// StartPendingAnswer records that a chat pressed Zelf antwoorden on a question
// of its account, which must still be open, and confirms update in the same
// transaction. A press on another question replaces it.
func (s *Store) StartPendingAnswer(ctx context.Context, chat, update int64, account, approval string, now time.Time) error {
	if !uuidPattern.MatchString(approval) || !uuidPattern.MatchString(account) {
		return ErrApprovalNotFound
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		// The account's row, the chat's, then the negotiation's, as an answer
		// takes them.
		if err := buyerAllowed(ctx, q, account); err != nil {
			return err
		}
		if err := lockBuyerChat(ctx, q, chat, account); err != nil {
			return err
		}
		a, err := q.ApprovalOf(ctx, approval)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && a.UserID != account {
			return ErrApprovalNotFound
		}
		if err != nil {
			return err
		}
		if _, err := q.LockNegotiationOf(ctx, db.LockNegotiationOfParams{ID: a.NegotiationID, UserID: account}); err != nil {
			return err
		}
		if a, err = q.ApprovalOf(ctx, approval); err != nil {
			return err
		}
		at, err := afterLock(ctx, q, now)
		if err != nil {
			return err
		}
		if err := stillAsking(a.Status, a.ExpiresAt, at); err != nil {
			return err
		}
		// Until the question expires, at the latest.
		expires := now.Add(PendingAnswerLifetime)
		if a.ExpiresAt.Before(expires) {
			expires = a.ExpiresAt
		}
		if err := q.SavePendingAnswer(ctx, db.SavePendingAnswerParams{ChatID: chat, UserID: account, ApprovalID: approval, Now: now, ExpiresAt: expires}); err != nil {
			return err
		}
		return confirmUpdate(ctx, q, update, now)
	})
}

// PendingAnswer is a chat that is typing its own answer.
type PendingAnswer struct {
	Account  string
	Approval string
	// Prompt is the bot's message asking for it, 0 before it was sent.
	Prompt int64
}

// PendingAnswerOf returns a chat's pending answer while it runs and the chat is
// still its account's.
func (s *Store) PendingAnswerOf(ctx context.Context, chat int64, now time.Time) (PendingAnswer, bool, error) {
	p, err := s.Queries.PendingAnswer(ctx, db.PendingAnswerParams{ChatID: chat, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return PendingAnswer{}, false, nil
	}
	if err != nil {
		return PendingAnswer{}, false, err
	}
	return PendingAnswer{Account: p.UserID, Approval: p.ApprovalID, Prompt: valueOf(p.PromptMessageID)}, true, nil
}

// SetPendingPrompt remembers the prompt the bot sent for a pending answer.
func (s *Store) SetPendingPrompt(ctx context.Context, chat int64, approval string, message int64) error {
	return s.Queries.SetPendingPrompt(ctx, db.SetPendingPromptParams{ChatID: chat, ApprovalID: approval, PromptMessageID: &message})
}

// DropPendingAnswer forgets a chat's pending answer: a command cancels it.
func (s *Store) DropPendingAnswer(ctx context.Context, chat int64) error {
	_, err := s.Queries.DeletePendingAnswer(ctx, chat)
	return err
}

func chatRef(chat int64) string {
	return "chat:" + strconv.FormatInt(chat, 10)
}

// ChatRef is how an answer from a Telegram chat records where it came from.
func ChatRef(chat int64) string { return chatRef(chat) }
