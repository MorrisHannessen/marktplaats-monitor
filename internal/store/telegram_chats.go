package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
)

// Every account links its own Telegram chat to the shared bot. Whatever links
// or unlinks a chat holds the same lock as a save of a watch's settings, so no
// web copy turns alerts on while another one unlinks.

const (
	telegramCodeLifetime = 10 * time.Minute
	// Every Telegram sheet makes a code as it opens, also the popup after each
	// new product, so this allows a busy first hour and still stops a flood.
	telegramCodesPerHour = 20
	telegramTestsPerHour = 3
	// Telegram picks a random ID for the next update after a week without any,
	// so a stored offset could skip it. Everything before an offset is confirmed
	// by the next poll, so an old one can simply be left out.
	telegramOffsetLifetime = 6 * 24 * time.Hour
)

var (
	// ErrTelegramLimit means too many link codes or test messages this hour.
	ErrTelegramLimit = i18n.E("telegram.link_limit")
	// ErrTelegramBrowserOnly means an agent asked for a link code for an account
	// that may use the AI buyer (#93).
	ErrTelegramBrowserOnly = i18n.E("telegram.link_browser_only")
	// ErrNoTelegramChat means the account has no chat to send to.
	ErrNoTelegramChat = i18n.E("telegram.link_first")
)

// The states of an account's link.
const (
	TelegramNotLinked = "none"
	TelegramLinked    = "linked"
	TelegramBlocked   = "blocked"
)

// TelegramLink is an account's link, as its page shows it. Bot is the bot's name,
// empty until an admin has saved a token.
type TelegramLink struct {
	State     string `json:"state"`
	FirstName string `json:"first_name"`
	Bot       string `json:"bot"`
}

// TelegramLink returns the link of an account.
func (s *Store) TelegramLink(ctx context.Context, userID string) (TelegramLink, error) {
	state, err := s.Queries.TelegramUpdateState(ctx)
	if err != nil {
		return TelegramLink{}, err
	}
	link := TelegramLink{State: TelegramNotLinked, Bot: state.TelegramBotUsername}
	chat, err := s.Queries.TelegramChatOfUser(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		// Without a token that opens, nobody reads what people send the bot, so a new
		// link would wait for nothing. The name can outlive the token.
		creds, err := s.Credentials()
		if err != nil {
			return TelegramLink{}, err
		}
		if creds.Token == "" {
			link.Bot = ""
		}
		return link, nil
	}
	if err != nil {
		return TelegramLink{}, err
	}
	link.State, link.FirstName = TelegramLinked, chat.FirstName
	if chat.BlockedAt != nil {
		link.State = TelegramBlocked
	}
	return link, nil
}

func hashTelegramCode(code string) []byte {
	sum := sha256.Sum256([]byte(code))
	return sum[:]
}

// NewTelegramCode makes a one-time code that links a chat to the account, and
// retires the account's older ones. Only its hash is kept. It checks no
// session, proof or key: only for tests. The app's routes must use
// NewTelegramCodeForSession or NewTelegramCodeForAgent.
func (s *Store) NewTelegramCode(ctx context.Context, userID string, now time.Time) (string, time.Time, error) {
	return s.newTelegramCode(ctx, userID, nil, nil, now)
}

// NewTelegramCodeForSession is NewTelegramCode for the browser of session,
// which must still work once the code is made (#107): a request that waited
// for a clean-up (Overal uitloggen, a new password) makes no code after it.
// A linked chat can approve the AI buyer's spending and outlives the session,
// so the session must have proved it's the owner in the last ReauthWindow
// (#158); else it is ErrReauthNeeded.
func (s *Store) NewTelegramCodeForSession(ctx context.Context, userID string, session []byte, now time.Time) (string, time.Time, error) {
	if session == nil {
		return "", time.Time{}, ErrSessionEnded
	}
	return s.newTelegramCode(ctx, userID, session, nil, now)
}

// NewTelegramCodeForAgent is NewTelegramCode for an AI agent that came with
// cred: it refuses an account that may use the AI buyer. The check holds the
// role lock, so a make-admin can't come between it and the new code (#93).
// The key or app must still work then (#158); else it is ErrAgentAccessEnded.
func (s *Store) NewTelegramCodeForAgent(ctx context.Context, userID string, cred AgentCred, now time.Time) (string, time.Time, error) {
	return s.newTelegramCode(ctx, userID, nil, &cred, now)
}

func (s *Store) newTelegramCode(ctx context.Context, userID string, session []byte, agent *AgentCred, now time.Time) (string, time.Time, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", time.Time{}, err
	}
	code := base64.RawURLEncoding.EncodeToString(random)
	expires := now.Add(telegramCodeLifetime)
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if session != nil {
			if _, err := lockSession(ctx, q, userID, session, now); err != nil {
				return err
			}
			// The proof counts at the time the locks are held, not when the
			// request came in: it may have waited past the window.
			if err := requireReauth(ctx, q, session, later(now, time.Now())); err != nil {
				return err
			}
		}
		if agent != nil {
			if err := agentAccessWorks(ctx, q, userID, *agent); err != nil {
				return err
			}
			buyer, err := q.BuyerAccountAllowed(ctx, userID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if buyer {
				return ErrTelegramBrowserOnly
			}
		}
		if err := q.DeleteOldLinkCodes(ctx, now.Add(-time.Hour)); err != nil {
			return err
		}
		n, err := q.CountLinkCodes(ctx, userID)
		if err != nil {
			return err
		}
		if n >= telegramCodesPerHour {
			return ErrTelegramLimit
		}
		if err = q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UsedAt: &now, UserID: userID}); err != nil {
			return err
		}
		return q.InsertLinkCode(ctx, db.InsertLinkCodeParams{CodeHash: hashTelegramCode(code), UserID: userID, CreatedAt: now, ExpiresAt: expires})
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return code, expires, nil
}

// MaskEmail shows an address as its first letter and its domain, such as
// j•••@voorbeeld.nl.
func MaskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 1 {
		return "•••"
	}
	first := []rune(email[:at])[0]
	return string(first) + "•••" + email[at:]
}

// AlertProduct is a product the bot sends alerts for.
type AlertProduct struct {
	Query    string
	MaxCents *int64
}

// LinkedChat says what LinkTelegramChat did.
type LinkedChat struct {
	// False when the code expired, was used or was replaced.
	Linked bool
	// The account it is linked to now.
	Email    string
	Language i18n.Lang
	// The products with alerts on now.
	Products []AlertProduct
	// Owned is the masked address of the account the chat is linked to,
	// when the code is another account's: the chat isn't moved, and the code
	// isn't used (#115). It moves after /ontkoppel and the link again, so
	// one tap on someone else's link can't take the chat over.
	Owned string
	// For is the masked address of the code's account, with Owned: the chat
	// sees whom the link is for before it unlinks.
	For string
	// Replaced is the account's earlier chat, unlinked by this one, or 0. It
	// gets a notice (#93): a chat that answers the AI buyer's questions
	// mustn't move without the old one hearing of it.
	Replaced int64
}

// LinkTelegramChat links a chat to the account of a code, and turns alerts on for
// its products with a maximum price. A chat that belongs to another account
// stays where it is: the code isn't used, and Owned and For say whose the
// chat is and whom the link is for (#115). update is the Telegram update
// this answers, or 0; it counts as handled either way.
func (s *Store) LinkTelegramChat(ctx context.Context, update int64, code string, chatID int64, firstName string, now time.Time) (LinkedChat, error) {
	var out LinkedChat
	err := s.telegramTx(ctx, update, now, func(q *db.Queries) error {
		peeked, err := q.PeekLinkCode(ctx, db.PeekLinkCodeParams{Now: now, CodeHash: hashTelegramCode(code)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		owner, err := q.TelegramChatOwner(ctx, chatID)
		if err == nil && owner.UserID != peeked {
			other, err := q.TelegramAccount(ctx, peeked)
			if err != nil {
				return err
			}
			out.Owned, out.For, out.Language = MaskEmail(owner.Email), MaskEmail(other.Email), parseLang(owner.Language)
			return nil
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		userID, err := q.TakeLinkCode(ctx, db.TakeLinkCodeParams{Now: &now, CodeHash: hashTelegramCode(code)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out.Linked = true
		if before, err := q.TelegramChatOfUser(ctx, userID); err == nil && before.ChatID != chatID && before.BlockedAt == nil {
			out.Replaced = before.ChatID
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err = q.SaveTelegramChat(ctx, db.SaveTelegramChatParams{UserID: userID, ChatID: chatID, FirstName: firstName, LinkedAt: now}); err != nil {
			return err
		}
		if err = q.TurnAlertsOnForUser(ctx, &userID); err != nil {
			return err
		}
		// The AI buyer starts afresh in this chat (#79): what the bot showed
		// before turns neutral, and only what comes next is sent.
		if err = q.RetireBuyerMessagesOfUser(ctx, db.RetireBuyerMessagesOfUserParams{UserID: &userID, Now: now}); err != nil {
			return err
		}
		if err = q.DeletePendingAnswersOfLink(ctx, db.DeletePendingAnswersOfLinkParams{ChatID: chatID, UserID: userID}); err != nil {
			return err
		}
		if err = q.EmptySharedTelegramChat(ctx); err != nil {
			return err
		}
		account, err := q.TelegramAccount(ctx, userID)
		if err != nil {
			return err
		}
		out.Email, out.Language = account.Email, parseLang(account.Language)
		out.Products, err = alertProducts(ctx, q, userID)
		return err
	})
	if err != nil {
		return LinkedChat{}, err
	}
	return out, nil
}

func alertProducts(ctx context.Context, q *db.Queries, userID string) ([]AlertProduct, error) {
	rows, err := q.AlertProductsOfUser(ctx, &userID)
	if err != nil {
		return nil, err
	}
	products := make([]AlertProduct, len(rows))
	for i, row := range rows {
		products[i] = AlertProduct{row.Query, row.AlertMaxCents}
	}
	return products, nil
}

// telegramTx runs fn with the watches locked, and moves the update offset past
// update in the same transaction: a crash either keeps both or repeats both.
// Update 0 is no Telegram update.
func (s *Store) telegramTx(ctx context.Context, update int64, now time.Time, fn func(q *db.Queries) error) error {
	return s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if update > 0 {
			if err := q.SetTelegramUpdateOffset(ctx, db.SetTelegramUpdateOffsetParams{UpdateOffset: update + 1, UpdatedAt: &now}); err != nil {
				return err
			}
		}
		return fn(q)
	})
}

// turnTelegramAlertsOff stops an account's alerts and cancels what is queued, so
// the scrapers don't keep queueing alerts that no one sends. With email alerts
// on (alert_email.go) they go on by email instead.
func turnTelegramAlertsOff(ctx context.Context, q *db.Queries, userID string, now time.Time) error {
	settings, err := q.UserAlertSettings(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && settings.AlertEmail {
		return nil
	}
	if err := q.TurnAlertsOffForUser(ctx, &userID); err != nil {
		return err
	}
	return q.CancelPendingAlertsOfUser(ctx, db.CancelPendingAlertsOfUserParams{FinishedAt: &now, UserID: &userID})
}

func unlinkTelegram(ctx context.Context, q *db.Queries, userID string, now time.Time) error {
	if _, err := q.DeleteTelegramChat(ctx, userID); err != nil {
		return err
	}
	return turnTelegramAlertsOff(ctx, q, userID, now)
}

// UnlinkTelegram unlinks the account's chat, turns its alerts off and cancels the
// pending ones. It gives the chat it unlinked, or 0 for none or a chat that blocked
// the bot, so that chat can be told (#93).
func (s *Store) UnlinkTelegram(ctx context.Context, userID string, now time.Time) (int64, error) {
	var was int64
	err := s.telegramTx(ctx, 0, now, func(q *db.Queries) error {
		was = 0
		before, err := q.TelegramChatOfUser(ctx, userID)
		if err == nil && before.BlockedAt == nil {
			was = before.ChatID
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return unlinkTelegram(ctx, q, userID, now)
	})
	if err != nil {
		return 0, err
	}
	return was, nil
}

// TelegramChatLanguage is the language of the account a chat is linked to. ok is
// false for a chat with no account.
func (s *Store) TelegramChatLanguage(ctx context.Context, chatID int64) (lang i18n.Lang, ok bool, err error) {
	owner, err := s.Queries.TelegramChatOwner(ctx, chatID)
	if errors.Is(err, pgx.ErrNoRows) {
		return i18n.Default, false, nil
	}
	if err != nil {
		return i18n.Default, false, err
	}
	return parseLang(owner.Language), true, nil
}

// UnlinkTelegramChat is UnlinkTelegram for a chat that said /stop. A chat without
// an account is left alone.
func (s *Store) UnlinkTelegramChat(ctx context.Context, update, chatID int64, now time.Time) error {
	return s.telegramTx(ctx, update, now, func(q *db.Queries) error {
		owner, err := q.TelegramChatOwner(ctx, chatID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return unlinkTelegram(ctx, q, owner.UserID, now)
	})
}

// BlockTelegramChat records that the user blocked the bot: Telegram said so, or
// refused a send with a 403. The account's alerts go off, as with unlinking, and
// the link stays so the page can say what happened.
func (s *Store) BlockTelegramChat(ctx context.Context, update, chatID int64, now time.Time) error {
	return s.telegramTx(ctx, update, now, func(q *db.Queries) error {
		userID, err := q.BlockTelegramChat(ctx, db.BlockTelegramChatParams{BlockedAt: &now, ChatID: chatID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return turnTelegramAlertsOff(ctx, q, userID, now)
	})
}

// UnblockTelegramChat restores a blocked chat, and turns alerts on the way linking
// does: the blocked card tells people to unblock the bot.
func (s *Store) UnblockTelegramChat(ctx context.Context, update, chatID int64, now time.Time) error {
	return s.telegramTx(ctx, update, now, func(q *db.Queries) error {
		userID, err := q.UnblockTelegramChat(ctx, chatID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return q.TurnAlertsOnForUser(ctx, &userID)
	})
}

// SkipTelegramUpdate moves the offset past an update that changes nothing.
func (s *Store) SkipTelegramUpdate(ctx context.Context, update int64, now time.Time) error {
	return s.Queries.SetTelegramUpdateOffset(ctx, db.SetTelegramUpdateOffsetParams{UpdateOffset: update + 1, UpdatedAt: &now})
}

// TelegramOffset is the offset to poll updates from: 0 for "the earliest
// unconfirmed one" when it was set too long ago to trust.
func (s *Store) TelegramOffset(ctx context.Context, now time.Time) (int64, error) {
	state, err := s.Queries.TelegramUpdateState(ctx)
	if err != nil {
		return 0, err
	}
	if state.TelegramUpdateAt == nil || now.Sub(*state.TelegramUpdateAt) > telegramOffsetLifetime {
		return 0, nil
	}
	return state.TelegramUpdateOffset, nil
}

// SyncTelegramBot records which bot the token belongs to. A different bot can't
// reach the chats of the old one, and its update IDs mean nothing to the stored
// offset, so every link and code goes, those accounts' alerts stop, and the
// offset starts over. It reports whether that happened.
func (s *Store) SyncTelegramBot(ctx context.Context, bot notify.Bot, now time.Time) (bool, error) {
	changed := false
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) (err error) {
		changed, err = syncTelegramBot(ctx, q, bot, now)
		return err
	})
	return changed, err
}

// SaveTelegramToken saves the token of the shared bot and records which bot that
// is (see SyncTelegramBot) in one step.
func (s *Store) SaveTelegramToken(ctx context.Context, token string, bot notify.Bot, now time.Time) (bool, error) {
	sealed, err := s.Keys.Seal(PlaceTelegramToken, []byte(token))
	if err != nil {
		return false, err
	}
	changed := false
	err = s.WithWatchesLocked(ctx, func(q *db.Queries) (err error) {
		if err = q.SaveTelegramCredentials(ctx, sealed); err != nil {
			return err
		}
		changed, err = syncTelegramBot(ctx, q, bot, now)
		return err
	})
	return changed, err
}

func syncTelegramBot(ctx context.Context, q *db.Queries, bot notify.Bot, now time.Time) (bool, error) {
	state, err := q.TelegramUpdateState(ctx)
	if err != nil {
		return false, err
	}
	changed := state.TelegramBotID != nil && *state.TelegramBotID != bot.ID
	if changed {
		users, err := q.DeleteAllTelegramChats(ctx)
		if err != nil {
			return false, err
		}
		for _, userID := range users {
			if err = turnTelegramAlertsOff(ctx, q, userID, now); err != nil {
				return false, err
			}
		}
		if err = q.DeleteLinkCodes(ctx); err != nil {
			return false, err
		}
		// The new bot can't edit the old one's messages (#79): they stay as
		// they are, and nothing refers to them any more.
		if err = q.DeleteAllBuyerMessages(ctx); err != nil {
			return false, err
		}
		if err = q.DeleteAllPendingAnswers(ctx); err != nil {
			return false, err
		}
		if err = q.SetTelegramUpdateOffset(ctx, db.SetTelegramUpdateOffsetParams{}); err != nil {
			return false, err
		}
	}
	return changed, q.SetTelegramBot(ctx, db.SetTelegramBotParams{BotID: &bot.ID, Username: bot.Username})
}

// TelegramAlertChat is the chat that account's messages go to, or ErrNoTelegramChat.
func (s *Store) TelegramAlertChat(ctx context.Context, userID string) (int64, error) {
	chat, err := s.Queries.TelegramChatOfUser(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && chat.BlockedAt != nil {
		return 0, ErrNoTelegramChat
	}
	return chat.ChatID, err
}

// DelayTelegramChat makes a chat wait: the sender leaves it out until then.
func (s *Store) DelayTelegramChat(ctx context.Context, chatID int64, until time.Time) error {
	return s.Queries.DelayTelegramChat(ctx, db.DelayTelegramChatParams{RetryAt: &until, ChatID: chatID})
}

// TelegramTest counts a test message of the account and returns the chat to send
// it to.
func (s *Store) TelegramTest(ctx context.Context, userID string, now time.Time) (int64, error) {
	row, err := s.Queries.CountTelegramTest(ctx, db.CountTelegramTestParams{WindowStart: now.Add(-time.Hour), Now: now, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoTelegramChat
	}
	if err != nil {
		return 0, err
	}
	if row.TestCount > telegramTestsPerHour {
		return 0, ErrTelegramLimit
	}
	return row.ChatID, nil
}

// WithTelegramUpdatesLock runs fn when no other web copy is reading Telegram's
// updates, and reports whether it ran.
func (s *Store) WithTelegramUpdatesLock(ctx context.Context, fn func() error) (bool, error) {
	return s.withConnectionLock(ctx, (*db.Queries).TryLockTelegramUpdates, (*db.Queries).UnlockTelegramUpdates, fn)
}
