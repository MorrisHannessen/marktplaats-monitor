package monitor

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/store"
)

// What the AI buyer's chat does with the bot (#79): presses on a question's
// buttons, the answer typed after Zelf antwoorden, and /stop. Every answer goes
// through store.AnswerApproval, as from the dashboard and MCP: the first one
// counts.

// ownAnswerKind is what Zelf antwoorden's words are: an instruction for the
// AI (the sketch's variant A) or the message to send (B).
const ownAnswerKind = buyer.Instruct

// handlePress answers a press on one of the buyer's buttons. The toast is the
// first thing sent, right after the store's work, and unpaced: Telegram stops
// waiting for it after a short while. The message itself is brought up to
// date by the Sender's round, the only one that edits it.
func (u *TelegramUpdates) handlePress(ctx context.Context, t *notify.Telegram, update int64, press *notify.CallbackQuery, now time.Time) error {
	toast, then := u.press(ctx, update, press, now)
	if err := t.AnswerCallback(ctx, press.ID, toast); err != nil && ctx.Err() == nil {
		// A press read again after a crash is too old to answer: never a reason
		// to read the update again.
		u.logger().Warn("answer a press on Telegram", "error", err)
	}
	if then != nil {
		then(t)
	}
	return u.Store.SkipTelegramUpdate(ctx, update, now)
}

// press does what a press asks and returns its toast, and what to send after
// it, if anything.
func (u *TelegramUpdates) press(ctx context.Context, update int64, press *notify.CallbackQuery, now time.Time) (string, func(*notify.Telegram)) {
	lang := botLanguage(press.From.LanguageCode)
	m := press.Message
	// Only a press in a private chat, by that chat's person, on a message the
	// bot sent there. An old message has no date, but has its chat and ID.
	if m == nil || m.Chat.Type != "private" || press.From.ID != m.Chat.ID || press.InlineMessageID != "" {
		return "", nil
	}
	negotiation, seq, pickupKey, isPickup := notify.ParsePickupData(press.Data)
	alert, isAlert := notify.ParseAlertData(press.Data)
	approval, key, ok := notify.ParseQuestionData(press.Data)
	if !ok && !isPickup && !isAlert {
		return "", nil
	}
	chat := m.Chat.ID
	account, linked, err := u.Store.ChatAccount(ctx, chat)
	if err != nil {
		u.logger().Error("read a chat's account", "error", err)
		return i18n.T(lang, "buyer.tg.toast.error"), nil
	}
	if !linked || account.Blocked {
		return i18n.T(lang, "buyer.tg.toast.not_yours"), nil
	}
	lang = account.Language
	if isAlert {
		// An account that can't use the buyer is told so first: nothing of
		// the listing or its rules is read for it.
		if !account.Buyer {
			return i18n.T(lang, "buyer.tg.toast.off"), nil
		}
		return u.alertPress(ctx, lang, account.Account, alert, chat, update, now), nil
	}
	if isPickup {
		return u.pickupPress(ctx, lang, account.Account, negotiation, store.PickupVia{Seq: seq, Chat: chat, Update: update}, pickupKey, now), nil
	}
	// Each store call checks again, in its transaction, that the chat is
	// still this account's, and confirms the update with what it did.
	switch key {
	case 'y', 'n':
		answer := buyer.Yes
		if key == 'n' {
			answer = buyer.No
		}
		// A Ja on a message that cut the text short (an old message, or a
		// press made up by hand) doesn't count: yes only on the dashboard.
		if answer == buyer.Yes {
			view, err := u.Store.Queries.QuestionView(ctx, approval)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				u.logger().Error("read a question", "error", err)
				return i18n.T(lang, "buyer.tg.toast.error"), nil
			}
			if err == nil && cutStep(lang, view.Step) {
				// Only for the account's own question: another one's is refused
				// below like any other press, so it doesn't tell that it exists.
				n, err := u.Store.Queries.StatusView(ctx, view.NegotiationID)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					u.logger().Error("read a question", "error", err)
					return i18n.T(lang, "buyer.tg.toast.error"), nil
				}
				if err == nil && n.UserID == account.Account {
					return i18n.T(lang, "buyer.tg.toast.cut"), nil
				}
			}
		}
		result, err := u.Store.AnswerApproval(ctx, store.AnswerInput{ApprovalID: approval, Account: account.Account, Answer: answer,
			Via: buyer.Telegram, From: store.ChatRef(chat), Chat: chat, Update: update}, now)
		if err != nil {
			return u.refusedToast(lang, result, err), nil
		}
		if answer == buyer.No {
			return i18n.T(lang, "buyer.tg.toast.no"), nil
		}
		toast := "buyer.tg.toast.yes"
		if n, err := u.Store.Queries.StatusView(ctx, result.Approval.NegotiationID); err == nil && n.DryRun {
			// A proefrit's Ja sends nothing (#79): the toast says so.
			toast = "buyer.tg.toast.yes_dry_run"
		}
		return i18n.T(lang, toast, plain(stepAction(lang, result.Approval.Step))), nil
	case 'p':
		if err := u.Store.PauseForApproval(ctx, chat, update, account.Account, approval, now); err != nil {
			return u.refusedToast(lang, store.AnswerResult{}, err), nil
		}
		return i18n.T(lang, "buyer.tg.toast.paused"), nil
	case 'o':
		if err := u.Store.StartPendingAnswer(ctx, chat, update, account.Account, approval, now); err != nil {
			return u.refusedToast(lang, store.AnswerResult{}, err), nil
		}
		if account.RetryAt != nil && account.RetryAt.After(now) {
			// Telegram asked to wait with this chat: the toast says enough, and
			// the next message still answers.
			return i18n.T(lang, "buyer.tg.toast.own"), nil
		}
		return i18n.T(lang, "buyer.tg.toast.own"), func(t *notify.Telegram) { u.askOwnAnswer(ctx, t, chat, approval, lang, now) }
	}
	return "", nil
}

// alertPress answers Laat de AI bieden under a deal alert (#79): it starts a
// dry run, a proefrit, on the alert's listing for the chat's account. The
// negotiation's status message says the rest, from the Sender's round.
func (u *TelegramUpdates) alertPress(ctx context.Context, lang i18n.Lang, account, alert string, chat, update int64, now time.Time) string {
	_, created, err := u.Store.StartDryRunFromAlert(ctx, account, alert, chat, update, now)
	switch {
	case err == nil && created:
		return i18n.T(lang, "buyer.tg.toast.dry_run")
	case err == nil:
		return i18n.T(lang, "buyer.tg.toast.dry_run_open")
	case errors.Is(err, store.ErrListingGone), errors.Is(err, store.ErrNegotiationProduct), errors.Is(err, store.ErrNegotiationListing):
		return i18n.T(lang, "buyer.tg.toast.alert_gone")
	case errors.Is(err, store.ErrBuyerRulesOff):
		return i18n.T(lang, "buyer.tg.toast.rules_off")
	case errors.Is(err, store.ErrNegotiationSeller):
		return i18n.T(lang, "buyer.tg.toast.seller_skipped")
	}
	return u.refusedToast(lang, store.AnswerResult{}, err)
}

// pickupPress answers a press under a pickup's reminder or "Gelukt?" (#81)
// for the chat's account. Lukt does nothing; the others go to the store,
// which refuses them for a pickup planned or moved after the message.
func (u *TelegramUpdates) pickupPress(ctx context.Context, lang i18n.Lang, account, negotiation string, via store.PickupVia, key byte, now time.Time) string {
	var err error
	toast := ""
	switch key {
	case 'k':
		return i18n.T(lang, "buyer.tg.toast.pickup_ok")
	case 'c':
		err, toast = u.Store.CantMakePickup(ctx, account, negotiation, via, now), "pickup_cant"
	case 'd':
		err, toast = u.Store.PickupDone(ctx, account, negotiation, via, now), "pickup_done"
	case 'f':
		err, toast = u.Store.PickupFailed(ctx, account, negotiation, via, now), "pickup_failed"
	}
	if errors.Is(err, store.ErrNoPickup) {
		return i18n.T(lang, "buyer.tg.toast.pickup_gone")
	}
	if err != nil {
		return u.refusedToast(lang, store.AnswerResult{}, err)
	}
	return i18n.T(lang, "buyer.tg.toast."+toast)
}

// askOwnAnswer sends the prompt for Zelf antwoorden, after the toast: the
// chat's next plain message answers. A 403 or 429 counts for the chat as for
// every other message.
func (u *TelegramUpdates) askOwnAnswer(ctx context.Context, t *notify.Telegram, chat int64, approval string, lang i18n.Lang, now time.Time) {
	if err := u.Pacer.Wait(ctx, chat); err != nil {
		return
	}
	prompt, err := t.ForChat(chat).SendForceReply(ctx, i18n.T(lang, "buyer.tg.own.prompt"), i18n.T(lang, "buyer.tg.own.placeholder"))
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		u.logger().Warn("ask for an own answer on Telegram", "error", err)
		refused, ok := errors.AsType[*notify.APIError](err)
		switch {
		case ok && refused.Code == http.StatusForbidden:
			err = u.Store.BlockTelegramChat(ctx, 0, chat, now)
		case ok && refused.Code == http.StatusTooManyRequests:
			err = u.Store.DelayTelegramChat(ctx, chat, now.Add(refused.RetryAfter))
		default:
			err = nil
		}
		if err != nil {
			u.logger().Error("note a refused prompt", "error", err)
		}
		return
	}
	if err := u.Store.SetPendingPrompt(ctx, chat, approval, prompt); err != nil {
		u.logger().Error("remember the own answer's prompt", "error", err)
	}
}

// refusedToast says why a press changed nothing.
func (u *TelegramUpdates) refusedToast(lang i18n.Lang, result store.AnswerResult, err error) string {
	switch {
	case errors.Is(err, store.ErrApprovalAnswered):
		return i18n.T(lang, "buyer.tg.toast.answered", answerWord(lang, result.Approval.Answer, result.Approval.AnsweredVia))
	case errors.Is(err, store.ErrApprovalExpired):
		return i18n.T(lang, "buyer.tg.toast.expired")
	case errors.Is(err, store.ErrApprovalNoLongerHolds):
		return i18n.T(lang, "buyer.tg.toast.no_longer_holds")
	case errors.Is(err, store.ErrApprovalSuperseded):
		return i18n.T(lang, "buyer.tg.toast.superseded")
	case errors.Is(err, store.ErrApprovalCancelled):
		return i18n.T(lang, "buyer.tg.toast.cancelled")
	case errors.Is(err, store.ErrNegotiationNotAllowed):
		// What Ja would do no longer fits where the negotiation is now.
		return i18n.T(lang, "buyer.tg.toast.not_now")
	case errors.Is(err, store.ErrApprovalNotFound), errors.Is(err, store.ErrNegotiationNotFound):
		return i18n.T(lang, "buyer.tg.toast.not_yours")
	case errors.Is(err, store.ErrBuyerOff):
		return i18n.T(lang, "buyer.tg.toast.off")
	case errors.Is(err, store.ErrBuyerStopped):
		return i18n.T(lang, "buyer.tg.toast.stopped")
	}
	u.logger().Error("answer a question from Telegram", "error", err)
	return i18n.T(lang, "buyer.tg.toast.error")
}

// plain strips the HTML of a message part, for a toast.
func plain(s string) string {
	return strings.NewReplacer("<b>", "", "</b>", "", "<i>", "", "</i>", "", "&#34;", `"`, "&#39;", "'", "&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(s)
}

// ownAnswer handles a plain message in a chat with a pending Zelf antwoorden;
// it reports whether there was one.
func (u *TelegramUpdates) ownAnswer(ctx context.Context, t *notify.Telegram, update int64, m *notify.Message, lang i18n.Lang, now time.Time) (bool, error) {
	pending, ok, err := u.Store.PendingAnswerOf(ctx, m.Chat.ID, now)
	if err != nil || !ok {
		return false, err
	}
	chat := m.Chat.ID
	text := strings.TrimSpace(m.Text)
	switch {
	case m.ReplyTo != nil && m.ReplyTo.MessageID != pending.Prompt:
		// A reply to an older prompt, or to another message: it may be meant
		// for another question, so it answers none. The pending answer stays.
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return true, err
		}
		u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.other_prompt"))
		return true, nil
	case text == "":
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return true, err
		}
		u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.text_only"))
		return true, nil
	case utf8.RuneCountInString(text) > buyer.MaxText:
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return true, err
		}
		u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.too_long", buyer.MaxText))
		return true, nil
	}
	// The answer, the end of the pending answer and the update's offset are
	// one transaction: an update read again after a crash finds no pending
	// answer, and is a plain message.
	_, err = u.Store.AnswerApproval(ctx, store.AnswerInput{ApprovalID: pending.Approval, Account: pending.Account, Answer: ownAnswerKind,
		Text: text, Via: buyer.Telegram, From: store.ChatRef(chat), Chat: chat, Update: update}, now)
	switch {
	case err == nil:
		u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.done"))
		return true, nil
	case errors.Is(err, store.ErrAnswerInvalid):
		// Too long or empty: the user tries again; the pending answer stays.
		if skipErr := u.Store.SkipTelegramUpdate(ctx, update, now); skipErr != nil {
			return true, skipErr
		}
		u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.too_long", buyer.MaxText))
		return true, nil
	case errors.Is(err, store.ErrApprovalAnswered), errors.Is(err, store.ErrApprovalExpired), errors.Is(err, store.ErrApprovalSuperseded),
		errors.Is(err, store.ErrApprovalCancelled), errors.Is(err, store.ErrApprovalNoLongerHolds):
		// Refused, and the pending answer ended with the update.
	case errors.Is(err, store.ErrApprovalNotFound), errors.Is(err, store.ErrBuyerOff), errors.Is(err, store.ErrBuyerStopped),
		errors.Is(err, store.ErrNegotiationNotAllowed):
		// Refused before anything was stored. A stopped buyer too: retrying
		// the update would hold up every later one, /hervat included.
		if dropErr := u.Store.DropPendingAnswer(ctx, chat); dropErr != nil {
			return true, dropErr
		}
		if skipErr := u.Store.SkipTelegramUpdate(ctx, update, now); skipErr != nil {
			return true, skipErr
		}
	default:
		return true, err
	}
	u.send(ctx, t, chat, i18n.T(lang, "buyer.tg.own.gone"))
	return true, nil
}

// stopBuyer is /stop for an account with the AI buyer: it stops the buyer
// for the account, pauses every open negotiation and keeps the link (#83).
func (u *TelegramUpdates) stopBuyer(ctx context.Context, t *notify.Telegram, update, chat int64, account store.ChatBuyer, now time.Time) error {
	// The stop, the pauses and the update's offset are one transaction.
	paused, err := u.Store.StopBuyer(ctx, account.Account, store.ViaTelegram, update, now)
	if err != nil {
		return err
	}
	text := i18n.T(account.Language, "buyer.tg.stop.none")
	if paused > 0 {
		text = i18n.N(account.Language, "buyer.tg.stop.paused", paused, paused)
	}
	// Always: this answer says what /stop did.
	u.send(ctx, t, chat, text)
	return nil
}

// resumeBuyer is /hervat and /resume (#83): the account's stop is lifted and
// what it paused goes on, unless an admin's switch still holds it.
func (u *TelegramUpdates) resumeBuyer(ctx context.Context, t *notify.Telegram, update, chat int64, account store.ChatBuyer, now time.Time) error {
	resumed, err := u.Store.ResumeBuyer(ctx, account.Account, store.ViaTelegram, chat, update, now)
	if errors.Is(err, store.ErrApprovalNotFound) {
		// The chat was unlinked meanwhile: it resumes nothing.
		return u.Store.SkipTelegramUpdate(ctx, update, now)
	}
	if errors.Is(err, store.ErrBuyerOff) {
		if err := u.Store.SkipTelegramUpdate(ctx, update, now); err != nil {
			return err
		}
		u.send(ctx, t, chat, i18n.T(account.Language, "buyer.tg.resume.off"))
		return nil
	}
	if err != nil {
		return err
	}
	text := i18n.T(account.Language, "buyer.tg.resume.none")
	if resumed > 0 {
		text = i18n.N(account.Language, "buyer.tg.resume", resumed, resumed)
	}
	if status, err := u.Store.BuyerStatus(ctx, account.Account, now); err == nil && !status.On {
		text = i18n.T(account.Language, "buyer.tg.resume.held")
	}
	u.send(ctx, t, chat, text)
	return nil
}
