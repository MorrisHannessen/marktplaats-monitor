package monitor

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

const (
	telegramPollTimeout = 20 * time.Second
	telegramRetryPause  = 30 * time.Second
	// Anyone can message the bot, so its simple answers are limited per chat.
	telegramReplyGap = 10 * time.Second
	// How many products a message names.
	telegramListedProducts = 5
)

// TelegramUpdates reads what people send the bot: /start with a code links a
// chat, /stop unlinks it (or pauses the AI buyer, buyer_presses.go), and
// Telegram reports a block or an unblock and the presses on the AI buyer's
// buttons. Every web
// copy runs one and one copy at a time reads, so none reads an update twice.
type TelegramUpdates struct {
	Store        *store.Store
	Pacer        *Pacer
	Site         string // The site's address for the messages; may be empty.
	TelegramBase string // Tests only; replaces https://api.telegram.org.
	Logger       *slog.Logger
	Now          func() time.Time
	PollTimeout  time.Duration // Tests only.

	token   string
	replied map[int64]time.Time
	refused map[int64]time.Time // The last refusal of another account's link, per chat.
}

func (u *TelegramUpdates) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *TelegramUpdates) logger() *slog.Logger {
	if u.Logger != nil {
		return u.Logger
	}
	return slog.Default()
}

// errNoTelegramBot means no admin has saved a token yet.
var errNoTelegramBot = errors.New("no Telegram bot token")

// Run reads updates until ctx ends.
func (u *TelegramUpdates) Run(ctx context.Context) {
	for ctx.Err() == nil {
		started := time.Now()
		ran, err := u.Store.WithTelegramUpdatesLock(ctx, func() error { return u.Poll(ctx) })
		pause := time.Second - time.Since(started) // Never a tight loop.
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, errNoTelegramBot), err == nil && !ran:
			pause = telegramRetryPause
		case err != nil:
			// A 409 means another poller reads this bot's updates, such as a local
			// copy using the prod bot.
			u.logger().Error("read Telegram updates", "error", err)
			pause = telegramRetryPause
		}
		if pause > 0 && marktplaats.WaitContext(ctx, pause) != nil {
			return
		}
	}
}

// Poll waits for updates once and handles what comes in. Call it holding the lock.
func (u *TelegramUpdates) Poll(ctx context.Context) error {
	creds, err := u.Store.Credentials()
	if err != nil {
		return err
	}
	t, err := notify.NewTelegram(creds.Token)
	if err != nil {
		return errNoTelegramBot
	}
	if u.TelegramBase != "" {
		t.BaseURL = u.TelegramBase
	}
	if creds.Token != u.token {
		bot, err := t.GetMe(ctx)
		if err != nil {
			return err
		}
		changed, err := u.Store.SyncTelegramBot(ctx, bot, u.now())
		if err != nil {
			return err
		}
		if changed {
			u.logger().Warn("the Telegram token belongs to another bot: every chat has to link again", "bot", bot.Username)
		}
		u.token = creds.Token
	}
	offset, err := u.Store.TelegramOffset(ctx, u.now())
	if err != nil {
		return err
	}
	timeout := u.PollTimeout
	if timeout == 0 {
		timeout = telegramPollTimeout
	}
	updates, err := t.Updates(ctx, offset, timeout)
	if err != nil {
		return err
	}
	for _, update := range updates {
		// A token saved during the poll: these updates may be the old bot's, and
		// the offset may have started over for the new one.
		current, err := u.Store.Credentials()
		if err != nil {
			return err
		}
		if current.Token != creds.Token {
			return nil
		}
		if err := u.handle(ctx, t, update); err != nil {
			return err // Not confirmed, so Telegram sends it again.
		}
	}
	return nil
}

func (u *TelegramUpdates) handle(ctx context.Context, t *notify.Telegram, update notify.Update) error {
	now := u.now()
	if update.CallbackQuery != nil {
		return u.handlePress(ctx, t, update.ID, update.CallbackQuery, now)
	}
	if update.Message != nil {
		return u.handleMessage(ctx, t, update.ID, update.Message, now)
	}
	if change := update.MyChatMember; change != nil && change.Chat.Type == "private" {
		switch change.NewChatMember.Status {
		case "kicked":
			return u.Store.BlockTelegramChat(ctx, update.ID, change.Chat.ID, now)
		case "member":
			return u.Store.UnblockTelegramChat(ctx, update.ID, change.Chat.ID, now)
		}
	}
	return u.Store.SkipTelegramUpdate(ctx, update.ID, now)
}

// parseCommand splits "/start@SomeBot code" into "/start" and "code".
func parseCommand(text string) (command, argument string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", ""
	}
	command, _, _ = strings.Cut(fields[0], "@")
	if len(fields) > 1 {
		argument = fields[1]
	}
	return strings.ToLower(command), argument
}

func (u *TelegramUpdates) handleMessage(ctx context.Context, t *notify.Telegram, update int64, m *notify.Message, now time.Time) error {
	command, argument := parseCommand(m.Text)
	chat := m.Chat.ID
	lang := botLanguage(m.From.LanguageCode)
	if m.Chat.Type != "private" {
		// Alerts are about one person's search. Other group talk is none of our
		// business, and a bot in a group only sees commands anyway.
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return err
		}
		if command == "/start" {
			u.reply(ctx, t, chat, botHelp(lang, u.Site, false), now)
		}
		return nil
	}
	account, linked, err := u.Store.ChatAccount(ctx, chat)
	if err != nil {
		return err
	}
	if linked {
		lang = account.Language
	}
	buyerChat := linked && account.Buyer
	// A chat typing its own answer to a question (Zelf antwoorden): a plain
	// message answers it, a command cancels it.
	if strings.HasPrefix(command, "/") {
		if err := u.Store.DropPendingAnswer(ctx, chat); err != nil {
			return err
		}
	} else if handled, err := u.ownAnswer(ctx, t, update, m, lang, now); handled || err != nil {
		return err
	}
	switch {
	case command == "/start" && argument != "":
		linked, err := u.Store.LinkTelegramChat(ctx, update, argument, chat, m.Chat.FirstName, now)
		if err != nil {
			return err
		}
		if linked.Owned != "" {
			// Another account's link: the chat stays, the code too (#115).
			// Not held back by another answer, as the answer to a link; only a
			// refusal of its own in the gap before is (#115).
			if spaced(&u.refused, chat, now) {
				u.send(ctx, t, chat, i18n.T(linked.Language, "telegram.bot.owned", linked.Owned, linked.For))
			}
			return nil
		}
		if !linked.Linked {
			u.reply(ctx, t, chat, botCodeInvalid(lang, u.Site), now)
			return nil
		}
		if linked.Replaced != 0 {
			u.send(ctx, t, linked.Replaced, i18n.T(linked.Language, "telegram.bot.replaced", linked.Email))
		}
		account, _, err := u.Store.ChatAccount(ctx, chat)
		if err != nil {
			return err
		}
		u.sendLinked(ctx, t, chat, linked, account.Buyer)
	case command == "/stop" && buyerChat:
		return u.stopBuyer(ctx, t, update, chat, account, now)
	case (command == "/hervat" || command == "/resume") && linked:
		return u.resumeBuyer(ctx, t, update, chat, account, now)
	// /stop is one thing for everyone (#83): without the buyer, it says the
	// buyer is off and how to unlink.
	case command == "/stop" && linked:
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return err
		}
		u.reply(ctx, t, chat, i18n.T(lang, "buyer.tg.stop.off"), now)
	case command == "/stop", command == "/ontkoppel", command == "/unlink":
		if err := u.Store.UnlinkTelegramChat(ctx, update, chat, now); err != nil {
			return err
		}
		if linked {
			// A linked chat always hears that it's unlinked, also right after
			// another answer (#115).
			u.send(ctx, t, chat, i18n.T(lang, "telegram.bot.unlinked"))
		} else {
			u.reply(ctx, t, chat, i18n.T(lang, "telegram.bot.unlinked"), now)
		}
	default:
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return err
		}
		u.reply(ctx, t, chat, botHelp(lang, u.Site, buyerChat), now)
	}
	return nil
}

// reply sends a simple answer, unless the chat just got one.
func (u *TelegramUpdates) reply(ctx context.Context, t *notify.Telegram, chat int64, text string, now time.Time) {
	if spaced(&u.replied, chat, now) {
		u.send(ctx, t, chat, text)
	}
}

// spaced reports whether chat's last time in seen is telegramReplyGap ago or
// more, and notes now as its last time when it is.
func spaced(seen *map[int64]time.Time, chat int64, now time.Time) bool {
	if *seen == nil {
		*seen = map[int64]time.Time{}
	}
	if last, ok := (*seen)[chat]; ok && now.Sub(last) < telegramReplyGap {
		return false
	}
	if len(*seen) > 1000 {
		for id, last := range *seen {
			if now.Sub(last) >= telegramReplyGap {
				delete(*seen, id)
			}
		}
	}
	(*seen)[chat] = now
	return true
}

// sendLinked answers a Start that linked: what the chat will get, with a button
// back to the site when it has a public https address (Telegram refuses others),
// then an example alert, so the chat shows what is coming.
func (u *TelegramUpdates) sendLinked(ctx context.Context, t *notify.Telegram, chat int64, linked store.LinkedChat, buyerChat bool) {
	text := botLinked(linked, buyerChat)
	if strings.HasPrefix(u.Site, "https://") {
		u.deliver(ctx, t, chat, func(to *notify.Telegram) error {
			err := to.SendPlainWithLink(ctx, text, i18n.T(linked.Language, "telegram.bot.back"), u.Site+"/")
			// A button Telegram refuses (a site it can't reach) must not cost the answer itself.
			if refused := (*notify.APIError)(nil); errors.As(err, &refused) && refused.Code == 400 {
				return to.SendPlain(ctx, text)
			}
			return err
		})
	} else {
		u.send(ctx, t, chat, text)
	}
	if sample := botSample(linked); sample != "" {
		u.deliver(ctx, t, chat, func(to *notify.Telegram) error { return to.Send(ctx, sample) })
	}
}

// send delivers a plain message once.
func (u *TelegramUpdates) send(ctx context.Context, t *notify.Telegram, chat int64, text string) {
	u.deliver(ctx, t, chat, func(to *notify.Telegram) error { return to.SendPlain(ctx, text) })
}

// deliver sends one message to chat, paced. A failed answer is logged and not
// retried: the update is already handled, and one bad chat must not stop the loop.
func (u *TelegramUpdates) deliver(ctx context.Context, t *notify.Telegram, chat int64, message func(*notify.Telegram) error) {
	if err := u.Pacer.Wait(ctx, chat); err != nil {
		return
	}
	if err := message(t.ForChat(chat)); err != nil && ctx.Err() == nil {
		u.logger().Warn("answer on Telegram", "error", err)
	}
}
