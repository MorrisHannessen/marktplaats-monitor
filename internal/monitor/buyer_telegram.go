package monitor

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/marktplaats"
	"marktplaats-monitor/internal/notify"
)

// The AI buyer's messages in Telegram (#79): each round of the Sender, after
// the alerts and under the same lock and pacing, open questions are sent with
// their buttons, questions that closed are edited to say what happened, each
// negotiation's news goes into its status message, and an idle notice or the
// end also gets a message of its own. Messages whose negotiation, question or
// account was deleted or blanked, or whose chat is no longer the account's,
// are made neutral and forgotten. Only this loop sends and edits these
// messages, so two web copies never fight over one.

const (
	// buyerRows is how many rows of each kind one round looks at.
	buyerRows = 50
	// buyerAttempts is how often a message Telegram refuses for itself is tried
	// before it counts as shown.
	buyerAttempts = 3
	// buyerPerChat is how many messages one chat gets in a round, at most, so
	// one chat's backlog doesn't keep the others (and the alerts) waiting. The
	// queries cap each kind per chat too, so other chats' rows are read.
	buyerPerChat = 5
	// A message to make neutral in a chat that blocks the bot and is no longer
	// linked is tried again once a day, this many times.
	buyerRetireTries = 30
	buyerRetireGap   = 24 * time.Hour
)

// errBuyerChatWaits means a chat can't be sent to any more this round.
var errBuyerChatWaits = errors.New("this chat waits")

// buyerRound is one round of the AI buyer's messages.
type buyerRound struct {
	s    *Sender
	t    *notify.Telegram
	now  time.Time
	q    *db.Queries
	lang map[int64]i18n.Lang
	// waits are the chats that can't be sent to any more this round; sent
	// counts what each chat got.
	waits map[int64]bool
	sent  map[int64]int
}

// buyerTelegram is the bot the buyer's messages go out with, or nil: none
// saved, or a test that replaces the alerts' notifier only.
func (s *Sender) buyerTelegram() (*notify.Telegram, error) {
	if s.Notifier != nil && s.TelegramBase == "" {
		return nil, nil
	}
	creds, err := s.Store.Credentials()
	if err != nil {
		return nil, err
	}
	t, err := notify.NewTelegram(creds.Token)
	if err != nil {
		return nil, nil
	}
	if s.TelegramBase != "" {
		t.BaseURL = s.TelegramBase
	}
	return t, nil
}

// sendBuyer sends and edits the AI buyer's messages; the caller holds the
// sender lock.
func (s *Sender) sendBuyer(ctx context.Context) error {
	// The pickups' reminders and "Gelukt?" (#81) are events first, also
	// without Telegram: the dashboard shows them too.
	if _, err := s.Store.PickupMessages(ctx, s.now()); err != nil {
		return err
	}
	t, err := s.buyerTelegram()
	if err != nil || t == nil {
		return err
	}
	r := &buyerRound{s: s, t: t, now: s.now(), q: s.Store.Queries, lang: map[int64]i18n.Lang{}, waits: map[int64]bool{}, sent: map[int64]int{}}
	if _, err := r.q.DropStalePendingAnswers(ctx, r.now); err != nil {
		return err
	}
	retire, err := r.q.BuyerMessagesToRetire(ctx, db.BuyerMessagesToRetireParams{Now: r.now, PerChat: buyerPerChat, RowLimit: buyerRows})
	if err != nil {
		return err
	}
	for _, row := range retire {
		if err := r.retire(ctx, row); err != nil && !errors.Is(err, errBuyerChatWaits) {
			return err
		}
	}
	news, err := r.q.NewBuyerQuestions(ctx, db.NewBuyerQuestionsParams{Now: r.now, PerChat: buyerPerChat, RowLimit: buyerRows})
	if err != nil {
		return err
	}
	for _, n := range news {
		if _, err := r.q.InsertBuyerMessage(ctx, db.InsertBuyerMessageParams{NegotiationID: &n.NegotiationID, ApprovalID: &n.ApprovalID,
			Kind: "question", UserID: &n.UserID, ChatID: n.ChatID, Now: r.now}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	questions, err := r.q.BuyerQuestionsToUpdate(ctx, db.BuyerQuestionsToUpdateParams{Now: r.now, MaxAttempts: buyerAttempts, PerChat: buyerPerChat, RowLimit: buyerRows})
	if err != nil {
		return err
	}
	for _, row := range questions {
		if err := r.question(ctx, row); err != nil && !errors.Is(err, errBuyerChatWaits) {
			return err
		}
	}
	statuses, err := r.q.BuyerStatusToUpdate(ctx, db.BuyerStatusToUpdateParams{Now: r.now, PerChat: buyerPerChat, RowLimit: buyerRows})
	if err != nil {
		return err
	}
	for _, row := range statuses {
		if err := r.status(ctx, row); err != nil && !errors.Is(err, errBuyerChatWaits) {
			return err
		}
	}
	notices, err := r.q.BuyerNoticesToSend(ctx, db.BuyerNoticesToSendParams{Now: r.now, MaxAttempts: buyerAttempts, PerChat: buyerPerChat, RowLimit: buyerRows})
	if err != nil {
		return err
	}
	for _, row := range notices {
		if err := r.notice(ctx, row); err != nil && !errors.Is(err, errBuyerChatWaits) {
			return err
		}
	}
	if err := r.sessionNotices(ctx); err != nil {
		return err
	}
	return r.limitNotices(ctx)
}

// sessionNotices tells an account once that its Marktplaats session stopped
// (#75): logged out, blocked, a captcha or a rate limit. Every action of the
// account waits until it is ok again.
func (r *buyerRound) sessionNotices(ctx context.Context) error {
	rows, err := r.q.SessionNoticesToSend(ctx, r.now)
	if err != nil {
		return err
	}
	for _, row := range rows {
		// The chat may have been linked to another account during the wait.
		mine, err := r.takeFor(ctx, row.ChatID, row.UserID)
		if errors.Is(err, errBuyerChatWaits) || err == nil && !mine {
			continue
		}
		if err != nil {
			return err
		}
		lang, ok := i18n.Parse(row.Language)
		if !ok {
			lang = i18n.Default
		}
		if err := r.t.ForChat(row.ChatID).SendPlain(ctx, i18n.T(lang, "buyer.tg.session."+row.Status)); err != nil {
			if _, err := r.refusal(ctx, row.ChatID, err); err != nil && !errors.Is(err, errBuyerChatWaits) {
				return err
			}
			continue
		}
		if err := r.q.MarkMarktplaatsSessionNotified(ctx, db.MarkMarktplaatsSessionNotifiedParams{UserID: row.UserID, Version: row.Version, Now: r.now}); err != nil {
			return err
		}
	}
	return nil
}

// take lets one more message go to chat this round, paced.
func (r *buyerRound) take(ctx context.Context, chat int64) error {
	if r.waits[chat] {
		return errBuyerChatWaits
	}
	if r.sent[chat] >= buyerPerChat {
		r.waits[chat] = true
		return errBuyerChatWaits
	}
	r.sent[chat]++
	return r.s.pacer().Wait(ctx, chat)
}

// takeFor is take for a message of account's: after the wait, the chat must
// still be that account's, or nothing is sent (ok false). A link that moves
// between this check and the send itself is the one gap left.
func (r *buyerRound) takeFor(ctx context.Context, chat int64, account string) (ok bool, err error) {
	if err := r.take(ctx, chat); err != nil {
		return false, err
	}
	return r.q.ChatIsAccounts(ctx, db.ChatIsAccountsParams{ChatID: chat, UserID: account})
}

// sendNew sends a row's first message. The row is marked as sending first: a
// row found still marked was interrupted between Telegram and the database,
// and Telegram may have the message.
func (r *buyerRound) sendNew(ctx context.Context, row string, chat int64, text string, buttons [][]notify.Button) (int64, error) {
	if err := r.q.SetBuyerMessageSending(ctx, db.SetBuyerMessageSendingParams{ID: row, Now: &r.now}); err != nil {
		return 0, err
	}
	id, err := r.t.ForChat(chat).SendButtons(ctx, text, buttons)
	if _, answered := errors.AsType[*notify.APIError](err); answered {
		// Telegram answered: nothing was sent.
		if clearErr := r.q.ClearBuyerMessageSending(ctx, db.ClearBuyerMessageSendingParams{ID: row, Now: r.now}); clearErr != nil {
			return 0, errors.Join(err, clearErr)
		}
	}
	return id, err
}

// interrupted logs a first send that may have reached Telegram before a
// crash. A question or a status message is sent again: it must be seen, and
// a copy too many is the lesser harm.
func (r *buyerRound) interrupted(sendingAt *time.Time, kind string) {
	if sendingAt != nil {
		r.s.logger().Warn("a buyer message may have been sent before; sending it again", "kind", kind)
	}
}

// language is the language of a chat's account.
func (r *buyerRound) language(ctx context.Context, chat int64) (i18n.Lang, error) {
	if lang, ok := r.lang[chat]; ok {
		return lang, nil
	}
	account, ok, err := r.s.Store.ChatAccount(ctx, chat)
	if err != nil {
		return i18n.Default, err
	}
	lang := i18n.Default
	if ok {
		lang = account.Language
	}
	r.lang[chat] = lang
	return lang, nil
}

// retire makes a message neutral and forgets it: its negotiation, question or
// account is gone or blanked, or the chat is no longer the account's or
// linked again. Only a success, or Telegram refusing it for good, ends it: a
// wait or an outage tries again later.
func (r *buyerRound) retire(ctx context.Context, row db.BuyerMessagesToRetireRow) error {
	if row.MessageID == nil {
		return r.q.DeleteBuyerMessage(ctx, row.ID)
	}
	lang, ok := i18n.Parse(row.Language)
	if !ok {
		var err error
		if lang, err = r.language(ctx, row.ChatID); err != nil {
			return err
		}
	}
	if err := r.take(ctx, row.ChatID); err != nil {
		return err
	}
	chat := r.t.ForChat(row.ChatID)
	err := chat.EditMessage(ctx, *row.MessageID, neutralHTML(lang, row.Product), nil)
	if err == nil || notify.NotModified(err) || notify.MessageGone(err) {
		return r.q.DeleteBuyerMessage(ctx, row.ID)
	}
	if refused, ok := errors.AsType[*notify.APIError](err); ok && refused.Code == http.StatusBadRequest {
		// Telegram won't take the new text: at least the buttons go.
		r.s.logger().Warn("Telegram refused to make a buyer message neutral", "description", refused.Description)
		if err := r.s.pacer().Wait(ctx, row.ChatID); err != nil {
			return err
		}
		err = chat.RemoveButtons(ctx, *row.MessageID)
		if gone, ok := errors.AsType[*notify.APIError](err); err == nil || ok && gone.Code == http.StatusBadRequest {
			return r.q.DeleteBuyerMessage(ctx, row.ID)
		}
	}
	refused, ok := errors.AsType[*notify.APIError](err)
	switch {
	case ok && refused.Code == http.StatusForbidden:
		// The chat blocks the bot. A linked chat is marked blocked and waits
		// for the unblock; one no longer linked is tried once a day, a while.
		wait := r.now.Add(buyerRetireGap)
		tries, dbErr := r.q.SetBuyerMessageWait(ctx, db.SetBuyerMessageWaitParams{ID: row.ID, NotBefore: &wait, Add: 1, Error: err.Error(), Now: r.now})
		if dbErr == nil && tries >= buyerRetireTries {
			dbErr = r.q.DeleteBuyerMessage(ctx, row.ID)
		}
		if dbErr != nil {
			return dbErr
		}
	case ok && refused.Code == http.StatusTooManyRequests:
		// Also for a chat no longer linked, which has no chat row to wait on.
		wait := r.now.Add(refused.RetryAfter)
		if _, dbErr := r.q.SetBuyerMessageWait(ctx, db.SetBuyerMessageWaitParams{ID: row.ID, NotBefore: &wait, Error: err.Error(), Now: r.now}); dbErr != nil {
			return dbErr
		}
	}
	_, err = r.refusal(ctx, row.ChatID, err)
	return err
}

// question sends or edits one question's message.
func (r *buyerRound) question(ctx context.Context, row db.BuyerQuestionsToUpdateRow) error {
	open := row.Wanted == "open" || row.Wanted == "waiting"
	if row.MessageID == nil && !open {
		// It closed before it was ever shown: nothing to say.
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: row.Wanted, Now: r.now})
	}
	if r.waits[row.ChatID] {
		return errBuyerChatWaits
	}
	lang, err := r.language(ctx, row.ChatID)
	if err != nil {
		return err
	}
	view, err := r.q.QuestionView(ctx, valueOr(row.ApprovalID))
	if err != nil {
		return err
	}
	text := questionHTML(lang, view, row.Wanted, r.now)
	var buttons [][]notify.Button
	if open {
		// Also while waiting for the user's own words: a button is the way out.
		buttons = questionButtons(lang, view.ID, cutStep(lang, view.Step))
	}
	if ok, err := r.takeFor(ctx, row.ChatID, valueOr(row.UserID)); !ok || err != nil {
		return err
	}
	chat := r.t.ForChat(row.ChatID)
	if row.MessageID == nil {
		r.interrupted(row.SendingAt, "question")
		id, err := r.sendNew(ctx, row.ID, row.ChatID, text, buttons)
		if err != nil {
			return r.failed(ctx, row.ID, row.ChatID, row.Wanted, 0, err)
		}
		return r.q.SetBuyerMessageSent(ctx, db.SetBuyerMessageSentParams{ID: row.ID, MessageID: &id, Shown: row.Wanted, Now: r.now})
	}
	err = chat.EditMessage(ctx, *row.MessageID, text, buttons)
	switch {
	case err == nil, notify.NotModified(err):
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: row.Wanted, Now: r.now})
	case notify.MessageGone(err) && open:
		// The user deleted it while it still asks: it is sent again.
		return r.q.SetBuyerMessageGone(ctx, db.SetBuyerMessageGoneParams{ID: row.ID, Now: r.now})
	case notify.MessageGone(err):
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: row.Wanted, Now: r.now})
	}
	if refused, ok := errors.AsType[*notify.APIError](err); ok && refused.Code == http.StatusBadRequest && !open {
		// Telegram won't take the new text of a closed question: at least its
		// buttons go, so nothing can be pressed on it.
		if err := r.s.pacer().Wait(ctx, row.ChatID); err != nil {
			return err
		}
		if removeErr := chat.RemoveButtons(ctx, *row.MessageID); removeErr == nil || notify.NotModified(removeErr) {
			r.s.logger().Warn("Telegram refused a closed question's text; its buttons are gone", "description", refused.Description)
			return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: row.Wanted, Now: r.now})
		}
	}
	return r.failed(ctx, row.ID, row.ChatID, row.Wanted, 0, err)
}

// status brings a negotiation's status message up to date, and queues a
// notice of its own for each new event that needs attention. A quiet one
// (the chat blocks the bot, or the account can't use the buyer now) takes the
// news in without a message and drops the notices not sent, so nothing of
// that time comes later.
func (r *buyerRound) status(ctx context.Context, row db.BuyerStatusToUpdateRow) error {
	if r.waits[row.ChatID] {
		return errBuyerChatWaits
	}
	id := valueOr(row.RowID)
	if row.Quiet {
		if id == "" {
			_, err := r.q.InsertBuyerMessage(ctx, db.InsertBuyerMessageParams{NegotiationID: &row.NegotiationID, Kind: "status",
				UserID: &row.UserID, ChatID: row.ChatID, ShownSeq: row.EventSeq, FromSeq: row.EventSeq, Now: r.now})
			return err
		}
		if err := r.q.DeleteUnsentNotices(ctx, db.DeleteUnsentNoticesParams{NegotiationID: &row.NegotiationID, ChatID: row.ChatID}); err != nil {
			return err
		}
		if row.PlaceBlanked && !row.ChatBlocked {
			// The pickup's place still goes (#101): drawn again with only what
			// it showed, and the news taken in.
			return r.drawStatus(ctx, row, id, row.ShownSeq, nil)
		}
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: id, Shown: "events", ShownSeq: row.EventSeq, Now: r.now})
	}
	// Only what happened after the message's start, the newest first.
	newest, err := r.q.NotableEvents(ctx, db.NotableEventsParams{NegotiationID: row.NegotiationID, After: row.FromSeq, UpTo: row.EventSeq, RowLimit: statusLines})
	if err != nil {
		return err
	}
	// A dry run lists what it would have sent too, from the link on.
	var unsent []db.BuyerAction
	if row.DryRun {
		if unsent, err = r.q.DryRunActions(ctx, db.DryRunActionsParams{NegotiationID: row.NegotiationID, After: row.LinkedAt, RowLimit: statusLines}); err != nil {
			return err
		}
	}
	// A dry run's message is drawn again at every change. A new one comes
	// at once when it started after the link (as the press asks), and
	// otherwise only with something to show, so a link brings no burst.
	// A pickup's place blanked since (#101): drawn again without it.
	draw := len(newest) > 0 && newest[0].Seq > row.ShownSeq || row.PlaceBlanked
	if row.DryRun && (id != "" || row.StartedAfterLink || len(unsent) > 0) {
		draw = true
	}
	if id == "" {
		id, err = r.q.InsertBuyerMessage(ctx, db.InsertBuyerMessageParams{NegotiationID: &row.NegotiationID, Kind: "status",
			UserID: &row.UserID, ChatID: row.ChatID, ShownSeq: row.ShownSeq, FromSeq: row.FromSeq, Now: r.now})
		if err != nil {
			return err
		}
	}
	if !draw {
		// Nothing that shows: taken in without a message.
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: id, Shown: "events", ShownSeq: row.EventSeq, Now: r.now})
	}
	ends, err := r.q.AttentionEvents(ctx, db.AttentionEventsParams{NegotiationID: row.NegotiationID, After: row.ShownSeq, UpTo: row.EventSeq})
	if err != nil {
		return err
	}
	for _, e := range ends {
		if !attention(e) {
			continue
		}
		if _, err := r.q.InsertBuyerMessage(ctx, db.InsertBuyerMessageParams{NegotiationID: &row.NegotiationID, Kind: "notice",
			UserID: &row.UserID, ChatID: row.ChatID, EventSeq: &e.Seq, Now: r.now}); err != nil {
			return err
		}
	}
	return r.drawStatus(ctx, row, id, row.EventSeq, unsent)
}

// drawStatus sends or edits a status message with the events after its
// from_seq up to upTo, and marks the news taken in. place_drawn_at keeps the
// pickup blanking read before the draw (#101).
func (r *buyerRound) drawStatus(ctx context.Context, row db.BuyerStatusToUpdateRow, id string, upTo int64, unsent []db.BuyerAction) error {
	newest, err := r.q.NotableEvents(ctx, db.NotableEventsParams{NegotiationID: row.NegotiationID, After: row.FromSeq, UpTo: upTo, RowLimit: statusLines})
	if err != nil {
		return err
	}
	slices.Reverse(newest)
	lang, err := r.language(ctx, row.ChatID)
	if err != nil {
		return err
	}
	view, err := r.q.StatusView(ctx, row.NegotiationID)
	if err != nil {
		return err
	}
	if ok, err := r.takeFor(ctx, row.ChatID, row.UserID); !ok || err != nil {
		return err
	}
	text := statusHTML(lang, view, newest, unsent, r.now)
	if row.MessageID == nil {
		r.interrupted(row.SendingAt, "status")
		message, err := r.sendNew(ctx, id, row.ChatID, text, nil)
		if err != nil {
			return r.failed(ctx, id, row.ChatID, "events", row.EventSeq, err)
		}
		return r.q.SetBuyerMessageSent(ctx, db.SetBuyerMessageSentParams{ID: id, MessageID: &message, Shown: "events", ShownSeq: row.EventSeq, Now: r.now,
			PlaceDrawnAt: row.PickupBlankedAt})
	}
	err = r.t.ForChat(row.ChatID).EditMessage(ctx, *row.MessageID, text, nil)
	switch {
	case notify.MessageGone(err):
		// Deleted by the user: the next round sends it as a new one.
		return r.q.SetBuyerMessageGone(ctx, db.SetBuyerMessageGoneParams{ID: id, Now: r.now})
	case err != nil && !notify.NotModified(err):
		return r.failed(ctx, id, row.ChatID, "events", row.EventSeq, err)
	}
	return r.q.SetBuyerStatusDrawn(ctx, db.SetBuyerStatusDrawnParams{ID: id, Shown: "events", ShownSeq: row.EventSeq, Now: r.now,
		PlaceDrawnAt: row.PickupBlankedAt})
}

// notice sends the message of its own for an event that needs attention, so
// the phone gives a push.
func (r *buyerRound) notice(ctx context.Context, row db.BuyerNoticesToSendRow) error {
	if r.waits[row.ChatID] {
		return errBuyerChatWaits
	}
	if row.SendingAt != nil {
		// Interrupted, and maybe sent: a push twice is worse than none, and the
		// status message says it too.
		r.s.logger().Warn("a buyer notice may have been sent before; not sending it again")
		return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: "unsure", Now: r.now})
	}
	negotiation := valueOr(row.NegotiationID)
	e, err := r.q.NegotiationEventAt(ctx, db.NegotiationEventAtParams{NegotiationID: negotiation, Seq: valueOrZero(row.EventSeq)})
	if err != nil {
		return err
	}
	switch e.Kind {
	case "pickup", "pickup_reminder", "pickup_check":
		// A pickup moved or dropped since: this one would show the new
		// pickup under buttons about the old one. The status message has it.
		last, err := r.q.LastPickupSeq(ctx, negotiation)
		if err != nil {
			return err
		}
		if last > e.Seq {
			return r.q.SetBuyerMessageShown(ctx, db.SetBuyerMessageShownParams{ID: row.ID, Shown: "stale", Now: r.now})
		}
	}
	view, err := r.q.StatusView(ctx, negotiation)
	if err != nil {
		return err
	}
	lang, err := r.language(ctx, row.ChatID)
	if err != nil {
		return err
	}
	if ok, err := r.takeFor(ctx, row.ChatID, valueOr(row.UserID)); !ok || err != nil {
		return err
	}
	message, err := r.sendNew(ctx, row.ID, row.ChatID, noticeHTML(lang, view, e), pickupButtons(lang, e))
	if err != nil {
		return r.failed(ctx, row.ID, row.ChatID, "sent", 0, err)
	}
	return r.q.SetBuyerMessageSent(ctx, db.SetBuyerMessageSentParams{ID: row.ID, MessageID: &message, Shown: "sent", Now: r.now})
}

func valueOrZero(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// failed deals with a send or an edit Telegram refused: a refusal of this
// message alone (a 400) is counted on its row, and after a few the row shows
// what it should without being sent, so it doesn't come back every round.
func (r *buyerRound) failed(ctx context.Context, row string, chat int64, shown string, shownSeq int64, err error) error {
	one, err := r.refusal(ctx, chat, err)
	if !one {
		return err
	}
	_, err = r.q.SetBuyerMessageFailed(ctx, db.SetBuyerMessageFailedParams{ID: row, Error: err.Error(), Now: r.now,
		MaxAttempts: buyerAttempts, Shown: shown, ShownSeq: shownSeq})
	return err
}

// refusal deals with what a refusal says about the chat or the bot, as the
// alerts' refused does: a 403 blocks the chat and a 429 makes it wait
// (errBuyerChatWaits), and a bad token or an outage makes everything wait. It
// reports a refusal of this one message (a 400), which doesn't make its chat
// wait, as one, with Telegram's reason as the error.
func (r *buyerRound) refusal(ctx context.Context, chat int64, err error) (one bool, _ error) {
	refused, ok := errors.AsType[*notify.APIError](err)
	switch {
	case ok && refused.Code == http.StatusForbidden:
		r.waits[chat] = true
		if err := r.s.Store.BlockTelegramChat(ctx, 0, chat, r.now); err != nil {
			return false, err
		}
		return false, errBuyerChatWaits
	case ok && refused.Code == http.StatusTooManyRequests:
		r.waits[chat] = true
		if err := r.s.Store.DelayTelegramChat(ctx, chat, r.now.Add(refused.RetryAfter)); err != nil {
			return false, err
		}
		return false, errBuyerChatWaits
	case ok && refused.Code == http.StatusBadRequest:
		r.s.logger().Warn("Telegram refused a buyer message", "description", refused.Description)
		return true, errors.New(refused.Description)
	}
	// A bad token or an outage says nothing about one chat: everything waits.
	delay := 5 * time.Minute
	if requestErr, ok := errors.AsType[*marktplaats.RequestError](err); ok {
		delay = max(delay, requestErr.RetryAfter)
	}
	if dbErr := r.s.Store.TelegramDelay(r.now.Add(delay)); dbErr != nil {
		return false, errors.Join(err, dbErr)
	}
	return false, err
}
