package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/testkit"
)

const testSessionCookie = "TEST_SESSION_COOKIE_9f8e7d"

func testSessionState() session.State {
	return session.State{Cookies: []session.Cookie{{Name: "mp_session", Value: testSessionCookie}}, UserAgent: "TestBrowser/1.0", XSRF: "TEST_XSRF_TOKEN_1a2b3c"}
}

func connectedStore(t *testing.T) (*Store, string, time.Time) {
	t.Helper()
	s := testStore(t)
	s.SessionLive = true
	admin := testkit.Admin(t, s.DB)
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := s.ConnectSession(t.Context(), admin, testSessionState(), now); err != nil {
		t.Fatal(err)
	}
	return s, admin, now
}

func sessionRow(t *testing.T, s *Store, user string) db.MarktplaatsSession {
	t.Helper()
	row, err := s.Queries.MarktplaatsSession(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// The session is sealed for its account: another account's row holding it
// doesn't open, and is dropped as needs_login rather than failing every
// request.
func TestASessionIsSealedPerAccount(t *testing.T) {
	s, admin, _ := connectedStore(t)
	for _, secret := range []string{testSessionCookie, "TEST_XSRF_TOKEN_1a2b3c", "TestBrowser/1.0"} {
		if found := findInDatabase(t, s, secret); len(found) != 0 {
			t.Errorf("the session is readable in %v", found)
		}
	}
	rec, err := s.LoadSession(t.Context(), admin)
	if err != nil || rec.Status != session.StatusOK || rec.State.XSRF != "TEST_XSRF_TOKEN_1a2b3c" || len(rec.State.Cookies) != 1 {
		t.Fatalf("LoadSession = %v, %v", rec.Status, err)
	}
	other := mustAccount(t, s, "other@example.com")
	execSQL(t, s, `INSERT INTO marktplaats_sessions (user_id, status, sealed, connected_at, status_at)
		SELECT $1, 'ok', sealed, now(), now() FROM marktplaats_sessions WHERE user_id = $2`, other, admin)
	rec, err = s.LoadSession(t.Context(), other)
	if err != nil || rec.Status != session.StatusNeedsLogin || len(rec.State.Cookies) != 0 {
		t.Fatalf("another account's session loads as %q (%v), want needs_login without it", rec.Status, err)
	}
	if row := sessionRow(t, s, other); row.Status != SessionNeedsLogin || row.Detail != session.DetailUnreadable || row.Sealed != nil {
		t.Errorf("the unreadable session wasn't dropped: %s %s", row.Status, row.Detail)
	}
	if _, err := s.LoadSession(t.Context(), mustAccount(t, s, "none@example.com")); !errors.Is(err, session.ErrNoSession) {
		t.Errorf("LoadSession without a row = %v", err)
	}
}

// Only an active admin connects: not a normal account, a deleted or a blocked
// admin.
func TestOnlyAnActiveAdminConnects(t *testing.T) {
	s := testStore(t)
	user := mustAccount(t, s, "user@example.com")
	admin := testkit.Admin(t, s.DB)
	if err := s.ConnectSession(t.Context(), admin, testSessionState(), time.Now()); !errors.Is(err, session.ErrOff) {
		t.Fatalf("ConnectSession while MARKTPLAATS_SESSION_LIVE is off = %v", err)
	}
	if _, err := s.Queries.MarktplaatsSession(t.Context(), admin); err == nil {
		t.Error("a session was stored while off")
	}
	s.SessionLive = true
	if err := s.ConnectSession(t.Context(), user, testSessionState(), time.Now()); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("ConnectSession for a normal account = %v", err)
	}
	for _, column := range []string{"deleted_at", "blocked_at"} {
		admin := testkit.Admin(t, s.DB)
		execSQL(t, s, `UPDATE users SET `+column+` = now() WHERE id = $1`, admin)
		if err := s.ConnectSession(t.Context(), admin, testSessionState(), time.Now()); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("ConnectSession with %s set = %v", column, err)
		}
		execSQL(t, s, `UPDATE users SET `+column+` = NULL WHERE id = $1`, admin)
	}
}

func TestSessionWritesNameTheirVersion(t *testing.T) {
	s, admin, now := connectedStore(t)
	ctx := t.Context()
	rec, err := s.LoadSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	st := rec.State
	st.Cookies[0].Value = "rotated"
	v, err := s.SaveSession(ctx, admin, rec.Version, st, now)
	if err != nil || v != rec.Version+1 {
		t.Fatalf("SaveSession = %d, %v", v, err)
	}
	if _, err := s.SaveSession(ctx, admin, rec.Version, st, now); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a write on an old version = %v, want ErrConflict", err)
	}
	if _, err := s.SaveSessionStatus(ctx, admin, rec.Version, session.StatusBlocked, "", now); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a status on an old version = %v, want ErrConflict", err)
	}
}

func TestAGoneSessionKeepsNothing(t *testing.T) {
	s, admin, now := connectedStore(t)
	ctx := t.Context()
	rec, err := s.LoadSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.SaveSessionStatus(ctx, admin, rec.Version, session.StatusNeedsLogin, session.DetailLoggedOut, now)
	if err != nil {
		t.Fatal(err)
	}
	if sessionRow(t, s, admin).Sealed != nil {
		t.Error("a gone session was kept")
	}
	if _, err := s.SaveSession(ctx, admin, v, rec.State, now); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a late write brought a gone session back: %v", err)
	}
	if _, ok, err := s.SessionView(ctx, admin); err != nil || ok {
		t.Errorf("a gone session still shows as connected (%v)", err)
	}
}

// The previous build's stop, which doesn't know the sealed column, drops the
// session too (the trigger), instead of failing.
func TestAnOldStopDropsTheSession(t *testing.T) {
	s, admin, _ := connectedStore(t)
	execSQL(t, s, `UPDATE marktplaats_sessions SET status = 'blocked', version = version + 1 WHERE user_id = $1`, admin)
	if row := sessionRow(t, s, admin); row.Sealed != nil || row.Status != SessionBlocked {
		t.Errorf("the previous build's stop kept the session (%s)", row.Status)
	}
}

func TestDisconnectForgetsTheSessionAndStopsNegotiations(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.SessionLive = true
	ctx := t.Context()
	if err := s.ConnectSession(ctx, admin, testSessionState(), now); err != nil {
		t.Fatal(err)
	}
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m100"), now)
	rec, err := s.LoadSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := s.DisconnectSession(ctx, admin, now)
	if err != nil || !ok {
		t.Fatalf("DisconnectSession = %v, %v", ok, err)
	}
	if _, ok, _ := s.SessionView(ctx, admin); ok {
		t.Error("the session is still there")
	}
	if row := sessionRow(t, s, admin); row.Sealed != nil || row.Status != SessionNeedsLogin || row.NotifiedAt == nil {
		t.Errorf("after the disconnect: %s, told %v", row.Status, row.NotifiedAt != nil)
	}
	if _, err := s.SaveSession(ctx, admin, rec.Version, rec.State, now); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a write after the disconnect = %v, want ErrConflict", err)
	}
	if state := negotiationState(t, s, id); state != "stopped" {
		t.Errorf("negotiation is %s after the disconnect", state)
	}
	if ok, err := s.DisconnectSession(ctx, admin, now); ok || err != nil {
		t.Errorf("a second disconnect = %v, %v", ok, err)
	}
}

// A row #75 made alone holds no session: it isn't shown as connected, a
// disconnect stops nothing, and the metrics count it as needs_login.
func TestARowWithoutASessionIsNone(t *testing.T) {
	s, admin, watch, now := buyerStore(t)
	s.SessionLive = true
	ctx := t.Context()
	id := startNegotiation(t, s, newNegotiation(admin, watch, "m101"), now)
	if _, err := s.SetSessionStatus(ctx, admin, 0, SessionRateLimited, "", now); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.SessionView(ctx, admin); ok || err != nil {
		t.Errorf("a row without a session shows as connected (%v)", err)
	}
	if ok, err := s.DisconnectSession(ctx, admin, now); ok || err != nil {
		t.Errorf("disconnecting nothing = %v, %v", ok, err)
	}
	if state := negotiationState(t, s, id); state == "stopped" {
		t.Error("disconnecting nothing stopped a negotiation")
	}
	counts, err := s.Queries.MarktplaatsSessionCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Status != SessionNeedsLogin {
			t.Errorf("the row counts as %s", c.Status)
		}
	}
}

func TestRemoveAdminDisconnectsTheSession(t *testing.T) {
	s := testStore(t)
	s.SessionLive = true
	ctx := t.Context()
	for _, email := range []string{"a@example.com", "b@example.com"} {
		mustAccount(t, s, email)
		if _, err := MakeAdmin(ctx, s.DB, email); err != nil {
			t.Fatal(err)
		}
	}
	var user string
	if err := s.DB.QueryRow(ctx, `SELECT id FROM users WHERE email = 'a@example.com'`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if err := s.ConnectSession(ctx, user, testSessionState(), time.Now()); err != nil {
		t.Fatal(err)
	}
	removed, err := RemoveAdmin(ctx, s.DB, "a@example.com")
	if err != nil || !removed.SessionDisconnected {
		t.Fatalf("RemoveAdmin = %+v, %v", removed, err)
	}
	if _, ok, _ := s.SessionView(ctx, user); ok {
		t.Error("a normal account kept its session")
	}
}

// A disconnect waits for a request under way on the session, so nothing goes
// out after it returned.
func TestDisconnectWaitsForARequestUnderWay(t *testing.T) {
	s, admin, now := connectedStore(t)
	locked, err := s.LockSession(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.DisconnectSession(t.Context(), admin, now)
		done <- err
	}()
	select {
	case err := <-done:
		locked.Unlock()
		t.Fatalf("the disconnect didn't wait (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	locked.Unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the disconnect never ended")
	}
}

func TestResealAndChecksCoverSessions(t *testing.T) {
	s, admin, _ := connectedStore(t)
	changing := withKeys(t, s, "n", "t")
	results, err := changing.Reseal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var done bool
	for _, r := range results {
		if r.Place == sessionPlace(admin) {
			done = r.State == ResealDone
		}
	}
	if !done {
		t.Fatalf("the session wasn't resealed: %+v", results)
	}
	newOnly := withKeys(t, s, "n", "")
	if rec, err := newOnly.LoadSession(t.Context(), admin); err != nil || rec.State.XSRF == "" {
		t.Fatalf("the resealed session doesn't open with the new key alone: %v", err)
	}
	readable := map[string]bool{}
	if err := withKeys(t, s, "z", "").sessionsReadable(t.Context(), readable); err != nil || readable[PlaceMarktplaatsSession] {
		t.Errorf("a session under an unknown key counts as readable: %v %v", readable, err)
	}
	if err := withKeys(t, s, "z", "").CheckStoredSecrets(t.Context()); err != nil {
		t.Errorf("the startup check stopped on an unreadable session: %v", err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.checkSessions(gone); err == nil {
		t.Error("the startup check passed without reading the sessions")
	}
}

// #75's stop drops the sealed session too, and a row #75 made alone (no
// session) loads as needs_login, whatever its status says.
func TestAStopFromTheSenderDropsTheSession(t *testing.T) {
	s, admin, now := connectedStore(t)
	ctx := t.Context()
	state, err := s.MarktplaatsSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	tell, err := s.SetSessionStatus(ctx, admin, state.Version, SessionNeedsLogin, "", now.Add(time.Minute))
	if err != nil || !tell {
		t.Fatalf("stop: tell %v, %v", tell, err)
	}
	if sessionRow(t, s, admin).Sealed != nil {
		t.Fatal("a stop kept the sealed session")
	}
	if state, err = s.MarktplaatsSession(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSessionStatus(ctx, admin, state.Version, SessionRateLimited, "", now); err != nil {
		t.Fatal(err)
	}
	rec, err := s.LoadSession(ctx, admin)
	if err != nil || rec.Status != session.StatusNeedsLogin {
		t.Fatalf("a row without a session loads as %q, %v", rec.Status, err)
	}
}

// Requests are counted before they go out, per Dutch day, up to the cap; a
// disconnect and a new connect keep the day's count.
func TestSessionRequestsCountPerDutchDay(t *testing.T) {
	s, admin, now := connectedStore(t)
	ctx := t.Context()
	late := time.Date(2026, 11, 18, 22, 30, 0, 0, time.UTC) // 23:30 in Amsterdam
	rec, err := s.LoadSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.ReserveSessionRequest(ctx, admin, rec.Connection, 3, late); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DisconnectSession(ctx, admin, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ConnectSession(ctx, admin, testSessionState(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveSessionRequest(ctx, admin, rec.Connection, 3, late); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a request of the old connection = %v, want ErrConflict", err)
	}
	if rec, err = s.LoadSession(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveSessionRequest(ctx, admin, rec.Connection, 3, late); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveSessionRequest(ctx, admin, rec.Connection, 3, late); !errors.Is(err, session.ErrDayCap) {
		t.Errorf("the fourth request of the day = %v, want ErrDayCap", err)
	}
	if err := s.ReserveSessionRequest(ctx, admin, rec.Connection, 3, late.Add(time.Hour)); err != nil {
		t.Errorf("the next Dutch day = %v", err)
	}
	if row := sessionRow(t, s, admin); row.RequestsToday != 1 {
		t.Errorf("requests on the next day = %d, want 1", row.RequestsToday)
	}
}

// Disconnecting and connecting again never gives a version a late write still
// holds, and the new connection is told apart from the old.
func TestAReconnectNeverReusesAVersion(t *testing.T) {
	s, admin, now := connectedStore(t)
	ctx := t.Context()
	old, err := s.LoadSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DisconnectSession(ctx, admin, now); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `DELETE FROM marktplaats_sessions WHERE user_id = $1`, admin)
	if err := s.ConnectSession(ctx, admin, testSessionState(), now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveSession(ctx, admin, old.Version, old.State, now); !errors.Is(err, session.ErrConflict) {
		t.Errorf("a write of the old session = %v, want ErrConflict", err)
	}
	fresh, err := s.LoadSession(ctx, admin)
	if err != nil || fresh.Connection.Equal(old.Connection) || fresh.Version == old.Version {
		t.Errorf("the new connection looks like the old one (%v)", err)
	}
}

// One request at a time per account, across web copies: a second lock waits
// for the first.
func TestASessionLockHoldsAcrossConnections(t *testing.T) {
	s, admin, _ := connectedStore(t)
	locked, err := s.LockSession(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	wait, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := s.LockSession(wait, admin); err == nil {
		t.Fatal("a second lock didn't wait for the first")
	}
	locked.Unlock()
	again, err := s.LockSession(t.Context(), admin)
	if err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	again.Unlock()
}

// A request under way needs one connection only: its lock's. On a pool of
// one it doesn't wait for a second.
func TestARequestNeedsOneConnection(t *testing.T) {
	s, admin, now := connectedStore(t)
	cfg := s.DB.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	small := *s
	small.DB, small.Queries = pool, db.New(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	locked, err := small.LockSession(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Unlock()
	rec, err := locked.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := locked.Reserve(ctx, rec.Connection, 0, now); err != nil {
		t.Fatal(err)
	}
	v, err := locked.Save(ctx, rec.Version, rec.State, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := locked.SaveStatus(ctx, v, session.StatusRateLimited, session.DetailRateLimited, now); err != nil {
		t.Fatal(err)
	}
}
