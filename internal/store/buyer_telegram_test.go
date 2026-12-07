package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/notify"
	"marktplaats-monitor/internal/testkit"
)

// secondAdmin is another admin with a product of their own.
func secondAdmin(t *testing.T, s *Store) (account, watch string) {
	t.Helper()
	account, err := s.CreateAccount("tweede@voorbeeld.nl", "een-lang-wachtwoord-1", i18n.NL)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET role = 'admin' WHERE id = $1`, account)
	testkit.EnableBuyer(t, s.DB, account)
	return account, newWatchOf(t, s, account)
}

// /stop pauses the account's running negotiations, not those of another
// account, and closes their questions.
func TestStopBuyer(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	asking := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	question := askPrice(t, s, asking, now, 27000)
	startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	paused := startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now)
	if err := s.PauseNegotiation(ctx, admin, paused, now); err != nil {
		t.Fatal(err)
	}
	finished := startNegotiation(t, s, newNegotiation(admin, watch, "m4"), now)
	if err := s.CancelNegotiation(ctx, admin, finished, now); err != nil {
		t.Fatal(err)
	}
	other, otherWatch := secondAdmin(t, s)
	theirs := startNegotiation(t, s, newNegotiation(other, otherWatch, "m5"), now)

	n, err := s.StopBuyer(ctx, admin, ViaTelegram, 77, now)
	if err != nil || n != 2 {
		t.Fatalf("paused %d, %v; want 2", n, err)
	}
	// The update is confirmed with the pauses.
	if state, err := s.Queries.TelegramUpdateState(ctx); err != nil || state.TelegramUpdateOffset != 78 {
		t.Fatalf("offset %d, %v", state.TelegramUpdateOffset, err)
	}
	var stillRunning int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM negotiations WHERE user_id = $1 AND finished_at IS NULL AND paused_at IS NULL`, admin).Scan(&stillRunning); err != nil || stillRunning != 0 {
		t.Fatalf("%d still running, %v", stillRunning, err)
	}
	var status string
	if err := s.DB.QueryRow(ctx, `SELECT status FROM approvals WHERE id = $1`, question.ID).Scan(&status); err != nil || status != "cancelled" {
		t.Fatalf("question %q, %v", status, err)
	}
	var theirsPaused bool
	if err := s.DB.QueryRow(ctx, `SELECT paused_at IS NOT NULL FROM negotiations WHERE id = $1`, theirs).Scan(&theirsPaused); err != nil || theirsPaused {
		t.Fatal("paused another account's negotiation")
	}
	if n, err := s.StopBuyer(ctx, admin, ViaTelegram, 0, now); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if _, err := s.StopBuyer(ctx, "nope", ViaTelegram, 0, now); err == nil {
		t.Fatal("a malformed account")
	}
}

// The Pauzeer button pauses its own account's negotiation only, from the
// chat linked to it, also for an account that can't use the buyer now.
func TestPauseForApproval(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	const chat = 555
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	a := askPrice(t, s, id, now, 27000)
	other, _ := secondAdmin(t, s)
	if err := s.PauseForApproval(ctx, 0, 0, other, a.ID, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("another account: %v", err)
	}
	if err := s.PauseForApproval(ctx, 0, 0, admin, "nope", now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("malformed: %v", err)
	}
	// A chat that isn't (or no longer is) the account's.
	if err := s.PauseForApproval(ctx, chat, 0, admin, a.ID, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("an unlinked chat: %v", err)
	}
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', now())`, admin, chat)
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, a.ID, now); err != nil {
		t.Fatal(err)
	}
	// Pausing always works, also for a blocked account.
	execSQL(t, s, `UPDATE users SET blocked_at = now() WHERE id = $1`, admin)
	if err := s.PauseForApproval(ctx, chat, 90, admin, a.ID, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET blocked_at = NULL WHERE id = $1`, admin)
	if state, err := s.Queries.TelegramUpdateState(ctx); err != nil || state.TelegramUpdateOffset != 91 {
		t.Fatalf("offset %d, %v", state.TelegramUpdateOffset, err)
	}
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now); ok {
		t.Fatal("the pending own answer stayed")
	}
	// A press again (or the update read again after a crash) counts as done.
	if err := s.PauseForApproval(ctx, chat, 90, admin, a.ID, now); err != nil {
		t.Fatalf("again: %v", err)
	}
	if kinds := eventKinds(t, s, id); kinds[len(kinds)-1] != eventPaused || kinds[len(kinds)-2] == eventPaused {
		t.Fatalf("events %v", kinds)
	}
	// Resumed: the old message doesn't pause it again.
	if err := s.ResumeNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseForApproval(ctx, 0, 0, admin, a.ID, now); !errors.Is(err, ErrApprovalCancelled) {
		t.Fatalf("after a resume: %v", err)
	}
	// An old message of an answered question doesn't pause what runs now.
	second := startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now)
	answered := askPrice(t, s, second, now, 27000)
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: answered.ID, Account: admin, Answer: buyer.No, Via: buyer.Dashboard}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.PauseForApproval(ctx, 0, 0, admin, answered.ID, now); !errors.Is(err, ErrApprovalAnswered) {
		t.Fatalf("an answered question: %v", err)
	}
	expired := askPrice(t, s, startNegotiation(t, s, newNegotiation(admin, watch, "m3"), now), now, 27000)
	if err := s.PauseForApproval(ctx, 0, 0, admin, expired.ID, now.Add(2*time.Hour)); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("an expired question: %v", err)
	}
	var paused int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM negotiations WHERE paused_at IS NOT NULL`).Scan(&paused); err != nil || paused != 0 {
		t.Fatalf("%d paused, %v", paused, err)
	}
}

// An answer holds the account's row until it commits: an admin made a user
// meanwhile waits for it, so no answer goes through on a role that changed.
func TestAnAnswerHoldsTheRole(t *testing.T) {
	s, admin, _, _ := buyerStore(t)
	ctx := t.Context()
	err := s.InTx(ctx, func(q *db.Queries) error {
		if err := buyerAllowed(ctx, q, admin); err != nil {
			return err
		}
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '200ms'`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = 'user' WHERE id = $1`, admin); err == nil {
			return errors.New("the role changed during an answer")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Pauzeer while the account is being deleted: one waits for the other, in
// the order an account delete takes its locks, so neither fails.
func TestPauseWhileDeletingTheAccount(t *testing.T) {
	s, _, _, now := buyerStore(t)
	ctx := t.Context()
	for round := range 8 {
		account, err := s.CreateAccount(fmt.Sprintf("pauze%d@voorbeeld.nl", round), "long enough password", "nl")
		if err != nil {
			t.Fatal(err)
		}
		buyerAdmin(t, s, account)
		watch := newWatchOf(t, s, account)
		id := startNegotiation(t, s, newNegotiation(account, watch, "m1"), now)
		a := askPrice(t, s, id, now, 20000)
		var pauseErr, deleteErr error
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			pauseErr = s.PauseForApproval(ctx, 0, 0, account, a.ID, now)
		})
		wg.Go(func() {
			<-start
			deleteErr = s.InTx(ctx, func(q *db.Queries) error {
				locked, err := q.LockAccount(ctx, account)
				if err != nil {
					return err
				}
				return s.deleteAccount(ctx, q, locked, true, "https://monitor.example/", now)
			})
		})
		close(start)
		wg.Wait()
		if deleteErr != nil || pauseErr != nil && !errors.Is(pauseErr, ErrApprovalCancelled) {
			t.Fatalf("round %d: pause %v, delete %v", round, pauseErr, deleteErr)
		}
	}
}

// Resume, take over and hand back let the AI or the user go on: only for an
// account that may use the buyer. Pause and cancel always work.
func TestGoingOnNeedsTheBuyer(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	if err := s.PauseNegotiation(ctx, admin, id, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE users SET blocked_at = now() WHERE id = $1`, admin)
	for name, do := range map[string]func(context.Context, string, string, time.Time) error{
		"resume": s.ResumeNegotiation, "take over": s.TakeOverNegotiation, "hand back": s.HandBackNegotiation,
	} {
		if err := do(ctx, admin, id, now); !errors.Is(err, ErrBuyerOff) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := s.CancelNegotiation(ctx, admin, id, now); err != nil {
		t.Fatalf("cancel: %v", err)
	}
}

// Zelf antwoorden: a pending answer per chat, for an open question of its
// account, that runs out with the question or after ten minutes.
func TestPendingAnswers(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	const chat = 555
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, $2, 'Sam', now())`, admin, chat)
	first := askPrice(t, s, startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now), now, 27000)
	second := askPrice(t, s, startNegotiation(t, s, newNegotiation(admin, watch, "m2"), now), now, 26000)

	other, otherWatch := secondAdmin(t, s)
	theirs := askPrice(t, s, startNegotiation(t, s, newNegotiation(other, otherWatch, "m3"), now), now, 25000)
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, theirs.ID, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("another account's question: %v", err)
	}

	if err := s.StartPendingAnswer(ctx, chat, 0, admin, first.ID, now); err != nil {
		t.Fatal(err)
	}
	// A press on another question replaces it.
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, second.ID, now); err != nil {
		t.Fatal(err)
	}
	p, ok, err := s.PendingAnswerOf(ctx, chat, now)
	if err != nil || !ok || p.Approval != second.ID || p.Account != admin || p.Prompt != 0 {
		t.Fatalf("%+v %v %v", p, ok, err)
	}
	if err := s.SetPendingPrompt(ctx, chat, second.ID, 42); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := s.PendingAnswerOf(ctx, chat, now); p.Prompt != 42 {
		t.Fatalf("prompt %d", p.Prompt)
	}
	// Ten minutes, then it is gone.
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now.Add(PendingAnswerLifetime)); ok {
		t.Fatal("still pending after ten minutes")
	}
	// Or as long as the question runs, if that is shorter.
	execSQL(t, s, `UPDATE approvals SET expires_at = $2 WHERE id = $1`, first.ID, now.Add(time.Minute))
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, first.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now.Add(time.Minute)); ok {
		t.Fatal("still pending after the question expired")
	}
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, first.ID, now.Add(time.Minute)); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("an expired question: %v", err)
	}

	// Words that don't fit keep it pending; good ones answer and end it.
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, second.ID, now); err != nil {
		t.Fatal(err)
	}
	p, _, _ = s.PendingAnswerOf(ctx, chat, now)
	own := func(text string, update int64) (AnswerResult, error) {
		return s.AnswerApproval(ctx, AnswerInput{ApprovalID: p.Approval, Account: p.Account, Answer: buyer.Instruct, Text: text,
			Via: buyer.Telegram, From: ChatRef(chat), Chat: chat, Update: update}, now)
	}
	if _, err := own("", 0); !errors.Is(err, ErrAnswerInvalid) {
		t.Fatalf("no words: %v", err)
	}
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now); !ok {
		t.Fatal("no words ended it")
	}
	// The answer, the end of the pending answer and the update's offset are
	// one transaction: an update is never read again after it.
	result, err := own("Bied €250 en vraag of ophalen kan", 300)
	if err != nil || result.Approval.Answer != string(buyer.Instruct) || result.Approval.AnsweredVia != string(buyer.Telegram) {
		t.Fatalf("%+v %v", result, err)
	}
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now); ok {
		t.Fatal("still pending after the answer")
	}
	if state, err := s.Queries.TelegramUpdateState(ctx); err != nil || state.TelegramUpdateOffset != 301 {
		t.Fatalf("offset %d, %v", state.TelegramUpdateOffset, err)
	}
	if _, err := own("iets anders", 0); !errors.Is(err, ErrApprovalAnswered) {
		t.Fatalf("other words: %v", err)
	}
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, second.ID, now); !errors.Is(err, ErrApprovalAnswered) {
		t.Fatalf("an answered question: %v", err)
	}

	// The chat moves to another account: its pending answer no longer counts.
	third := askPrice(t, s, startNegotiation(t, s, newNegotiation(admin, watch, "m4"), now), now, 24000)
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, third.ID, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE telegram_chats SET user_id = $1 WHERE chat_id = $2`, other, chat)
	if _, ok, _ := s.PendingAnswerOf(ctx, chat, now); ok {
		t.Fatal("pending for the old account")
	}
	// And a press from it no longer answers for the old account.
	if _, err := s.AnswerApproval(ctx, AnswerInput{ApprovalID: third.ID, Account: admin, Answer: buyer.No, Via: buyer.Telegram,
		From: ChatRef(chat), Chat: chat}, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("a moved chat: %v", err)
	}
	if err := s.StartPendingAnswer(ctx, chat, 0, admin, third.ID, now); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("own answer from a moved chat: %v", err)
	}
}

// A deleted account keeps its row (deleted_at): its Telegram messages are
// still picked to turn neutral, without the product.
func TestADeletedAccountsMessagesRetire(t *testing.T) {
	s, _, _, now := buyerStore(t)
	ctx := t.Context()
	account, watch := secondAdmin(t, s)
	id := startNegotiation(t, s, newNegotiation(account, watch, "m1"), now)
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 777, 'Kim', now())`, account)
	execSQL(t, s, `INSERT INTO telegram_buyer_messages (negotiation_id, kind, user_id, chat_id, message_id, shown) VALUES ($1, 'status', $2, 777, 5, 'events')`, id, account)
	retire := func() []db.BuyerMessagesToRetireRow {
		rows, err := s.Queries.BuyerMessagesToRetire(ctx, db.BuyerMessagesToRetireParams{Now: now, PerChat: 5, RowLimit: 50})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if rows := retire(); len(rows) != 0 {
		t.Fatalf("retired before the delete: %+v", rows)
	}
	execSQL(t, s, `UPDATE users SET role = 'user' WHERE id = $1`, account)
	if err := s.InTx(ctx, func(q *db.Queries) error {
		locked, err := q.LockAccount(ctx, account)
		if err != nil {
			return err
		}
		return s.deleteAccount(ctx, q, locked, true, "https://monitor.example/", now)
	}); err != nil {
		t.Fatal(err)
	}
	rows := retire()
	if len(rows) != 1 || rows[0].Product != "" || rows[0].ChatID != 777 {
		t.Fatalf("after the delete: %+v", rows)
	}
}

// Another bot can't edit the old one's messages: they are forgotten, with the
// pending own answers.
func TestAnotherBotForgetsBuyerMessages(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	a := askPrice(t, s, id, now, 27000)
	if _, err := s.SyncTelegramBot(ctx, notify.Bot{ID: 1, Username: "OudeBot"}, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 555, 'Sam', now())`, admin)
	execSQL(t, s, `INSERT INTO telegram_buyer_messages (negotiation_id, approval_id, kind, user_id, chat_id, message_id, shown) VALUES ($1, $2, 'question', $3, 555, 5, 'open')`, id, a.ID, admin)
	if err := s.StartPendingAnswer(ctx, 555, 0, admin, a.ID, now); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.SyncTelegramBot(ctx, notify.Bot{ID: 2, Username: "NieuweBot"}, now); err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	var messages, pending int
	if err := s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM telegram_buyer_messages), (SELECT count(*) FROM telegram_pending_answers)`).Scan(&messages, &pending); err != nil || messages+pending != 0 {
		t.Fatalf("%d messages, %d pending answers left, %v", messages, pending, err)
	}
}
