package store

import (
	"errors"
	"testing"
	"time"

	"marktplaats-monitor/internal/buyer"
)

// A stopped session holds every action of its account (#75); a release
// hands one back unsent and not counted as an attempt.
func TestStoppedSessionHoldsItsActions(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})

	// No row yet: claimable, the sender finds no session.
	a, err := s.ClaimActionPaced(ctx, "sender", now, testLease, Pace{Gap: 15 * time.Second, Day: 100})
	if err != nil {
		t.Fatal(err)
	}
	if a.Attempts != 1 || a.ConversationID != "" || a.ItemID != "m1" {
		t.Fatalf("claimed %+v", a)
	}
	if err := s.ReleaseAction(ctx, a.ID, a.ClaimID, now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ReleaseAction(ctx, a.ID, a.ClaimID, now, false); !errors.Is(err, ErrActionClaimLost) {
		t.Fatalf("a second release: %v", err)
	}
	tell, err := s.SetSessionStatus(ctx, admin, 0, SessionNeedsLogin, "", now)
	if err != nil || !tell {
		t.Fatalf("a new stop is told: %v %v", tell, err)
	}
	// A late first write finds the row there.
	if _, err := s.SetSessionStatus(ctx, admin, 0, SessionBlocked, "", now); !errors.Is(err, ErrSessionChanged) {
		t.Fatalf("a second insert: %v", err)
	}
	if _, err := s.ClaimActionPaced(ctx, "sender", now, testLease, Pace{}); !errors.Is(err, ErrNoAction) {
		t.Fatalf("a stopped session's action: %v", err)
	}
	// Told once; the same status again tells nothing.
	if err := s.SessionNotified(ctx, admin, 1, now); err != nil {
		t.Fatal(err)
	}
	if tell, err := s.SetSessionStatus(ctx, admin, 1, SessionNeedsLogin, "", now.Add(time.Minute)); err != nil || tell {
		t.Fatalf("told again: %v %v", tell, err)
	}
	got, err := s.MarktplaatsSession(ctx, admin)
	if err != nil || got.Status != SessionNeedsLogin || !got.StatusAt.Equal(now) || !got.Notified || got.Version != 2 {
		t.Fatalf("session %+v %v", got, err)
	}
	// A new stop is told again.
	if tell, _ := s.SetSessionStatus(ctx, admin, 2, SessionBlocked, "", now.Add(2*time.Minute)); !tell {
		t.Fatal("a new status is told")
	}
	if _, err := s.SetSessionStatus(ctx, admin, 3, "weird", "", now); err == nil {
		t.Fatal("an unknown status")
	}

	// #74 connects again; a stop read before that doesn't undo it.
	if _, err := s.SetSessionStatus(ctx, admin, 3, SessionOK, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionStatus(ctx, admin, 3, SessionNeedsLogin, "", now); !errors.Is(err, ErrSessionChanged) {
		t.Fatalf("a late stop: %v", err)
	}
	if err := s.SetConversation(ctx, admin, id, "c-1"); err != nil {
		t.Fatal(err)
	}
	b, err := s.ClaimActionPaced(ctx, "sender", now, testLease, Pace{})
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != a.ID || b.Attempts != 1 || b.Unsure || b.ConversationID != "c-1" {
		t.Fatalf("the released action, as new: %+v", b)
	}
	if err := s.FinishAction(ctx, b.ID, b.ClaimID, ActionResult{Sent: true, ExternalID: "msg-1"}, now); err != nil {
		t.Fatal(err)
	}
	chats, err := s.ChatsToRead(ctx)
	if err != nil || len(chats) != 1 || chats[0].NegotiationID != id || chats[0].ConversationID != "c-1" || chats[0].HasBid {
		t.Fatalf("chats %+v %v", chats, err)
	}
}

// The pace: a gap after an account's last action, and a cap a day.
func TestClaimPace(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"}, buyer.Send{Kind: buyer.SendMessage, Text: "Nog iets"})
	pace := Pace{Gap: 15 * time.Second, Day: 2}
	a, err := s.ClaimActionPaced(ctx, "sender", now, testLease, pace)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishAction(ctx, a.ID, a.ClaimID, ActionResult{Sent: true}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimActionPaced(ctx, "sender", now.Add(10*time.Second), testLease, pace); !errors.Is(err, ErrNoAction) {
		t.Fatalf("within the gap: %v", err)
	}
	if _, err := s.ClaimActionPaced(ctx, "sender", now.Add(10*time.Second), testLease, Pace{Gap: 15 * time.Second, Day: 1}); !errors.Is(err, ErrNoAction) {
		t.Fatalf("over the day's cap: %v", err)
	}
	if _, err := s.ClaimActionPaced(ctx, "sender", now.Add(20*time.Second), testLease, pace); err != nil {
		t.Fatalf("after the gap: %v", err)
	}
}

// An action handed back after an error waits for its retry time, and the
// release is counted; one handed back for a stop isn't.
func TestReleaseWaitsForItsRetry(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	queueStep(t, s, id, now, buyer.Send{Kind: buyer.SendMessage, Text: "Hoi"})
	a, err := s.ClaimActionPaced(ctx, "sender", now, testLease, Pace{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Releases != 0 || a.CreatedAt.IsZero() {
		t.Fatalf("claimed %+v", a)
	}
	if err := s.ReleaseAction(ctx, a.ID, a.ClaimID, now.Add(time.Minute), true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimActionPaced(ctx, "sender", now.Add(30*time.Second), testLease, Pace{}); !errors.Is(err, ErrNoAction) {
		t.Fatalf("before its retry: %v", err)
	}
	b, err := s.ClaimActionPaced(ctx, "sender", now.Add(time.Minute), testLease, Pace{})
	if err != nil || b.Releases != 1 || b.Attempts != 1 {
		t.Fatalf("at its retry: %+v %v", b, err)
	}
	if err := s.ReleaseAction(ctx, b.ID, b.ClaimID, now.Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	c, err := s.ClaimActionPaced(ctx, "sender", now.Add(time.Minute), testLease, Pace{})
	if err != nil || c.Releases != 1 {
		t.Fatalf("a stop's release isn't counted: %+v %v", c, err)
	}
}

func TestSessionNoticesToSend(t *testing.T) {
	s, admin, _, now := buyerStore(t)
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, `INSERT INTO telegram_chats (user_id, chat_id, first_name, linked_at) VALUES ($1, 42, 'Sam', now())`, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionStatus(ctx, admin, 0, SessionChallenged, "", now); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Queries.SessionNoticesToSend(ctx, now)
	if err != nil || len(rows) != 1 || rows[0].ChatID != 42 || rows[0].Status != SessionChallenged {
		t.Fatalf("notices %+v %v", rows, err)
	}
	// A reconnect and a stop again while the notice went out: the first
	// notice doesn't count for the second stop.
	if _, err := s.SetSessionStatus(ctx, admin, 1, SessionOK, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionStatus(ctx, admin, 2, SessionChallenged, "", now); err != nil {
		t.Fatal(err)
	}
	if err := s.SessionNotified(ctx, admin, rows[0].Version, now); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.Queries.SessionNoticesToSend(ctx, now); len(rows) != 1 || rows[0].Version != 3 {
		t.Fatalf("the second stop is told: %+v", rows)
	}
	if err := s.SessionNotified(ctx, admin, 3, now); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.Queries.SessionNoticesToSend(ctx, now); len(rows) != 0 {
		t.Fatalf("told once: %+v", rows)
	}
}

// A rate limit lifts on its own after the pause.
func TestRateLimitsLift(t *testing.T) {
	s, admin, _, now := buyerStore(t)
	ctx := t.Context()
	if _, err := s.SetSessionStatus(ctx, admin, 0, SessionRateLimited, "", now); err != nil {
		t.Fatal(err)
	}
	if err := s.LiftRateLimits(ctx, now.Add(10*time.Minute), 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.MarktplaatsSession(ctx, admin); got.Status != SessionRateLimited {
		t.Fatalf("lifted early: %+v", got)
	}
	if err := s.LiftRateLimits(ctx, now.Add(16*time.Minute), 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.MarktplaatsSession(ctx, admin); got.Status != SessionOK || got.Version != 2 {
		t.Fatalf("not lifted: %+v", got)
	}
}

// The reader reads only an admin's account that isn't blocked, and knows
// when each negotiation started.
func TestChatsToReadSkipsBlockedAccounts(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	ctx := t.Context()
	startNegotiation(t, s, newNegotiation(admin, watch, "m1"), now)
	if _, err := s.SetSessionStatus(ctx, admin, 0, SessionOK, "", now); err != nil {
		t.Fatal(err)
	}
	chats, err := s.ChatsToRead(ctx)
	if err != nil || len(chats) != 1 || chats[0].Since.IsZero() {
		t.Fatalf("chats %+v %v", chats, err)
	}
	if _, err := s.DB.Exec(ctx, `UPDATE users SET blocked_at = now() WHERE id = $1`, admin); err != nil {
		t.Fatal(err)
	}
	if chats, err := s.ChatsToRead(ctx); err != nil || len(chats) != 0 {
		t.Fatalf("a blocked account is read: %+v %v", chats, err)
	}
}

// The claim's pace has an index.
func TestThePaceHasAnIndex(t *testing.T) {
	s, _, _, _ := buyerStore(t)
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT count(*) FROM pg_indexes WHERE indexname = 'buyer_actions_finished_idx'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("index %d %v", n, err)
	}
}
