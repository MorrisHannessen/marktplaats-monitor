package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/buyer"
	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/marktplaats/session"
	"marktplaats-monitor/internal/secrets"
)

// The state of an account's Marktplaats session (#75), the same as
// session.Status. #74 keeps the session itself and writes SessionOK when it
// connects; the sender and the session write a stop.
const (
	SessionOK          = "ok"
	SessionNeedsLogin  = "needs_login"
	SessionBlocked     = "blocked"
	SessionChallenged  = "challenged"
	SessionRateLimited = "rate_limited"
)

// SessionStatuses are all statuses, each written in the metrics.
var SessionStatuses = []string{SessionOK, SessionNeedsLogin, SessionBlocked, SessionChallenged, SessionRateLimited}

// MarktplaatsSession is the state of one account's session. An account
// without one has no session yet: Status is SessionNeedsLogin.
type MarktplaatsSession struct {
	Status string
	// UserID is the account's own Marktplaats user ID, "" while unknown.
	UserID   string
	Detail   string
	StatusAt time.Time
	Notified bool
	// Version is the row's version, 0 without one: a write names the one it read.
	Version int64
}

// ErrSessionChanged: the session was written since it was read (#74
// connected again, ...); the write didn't happen.
var ErrSessionChanged = session.ErrConflict

// MarktplaatsSession reads the state of account's session.
func (s *Store) MarktplaatsSession(ctx context.Context, account string) (MarktplaatsSession, error) {
	row, err := s.Queries.MarktplaatsSession(ctx, account)
	if errors.Is(err, pgx.ErrNoRows) {
		return MarktplaatsSession{Status: SessionNeedsLogin}, nil
	}
	if err != nil {
		return MarktplaatsSession{}, err
	}
	return MarktplaatsSession{Status: row.Status, UserID: row.MpUserID, Detail: row.Detail, StatusAt: row.StatusAt, Notified: row.NotifiedAt != nil, Version: row.Version}, nil
}

// SetSessionStatus sets account's session status, when the session is
// still at version (0: no row yet), else ErrSessionChanged. tell is true
// when the user hasn't been told of this status yet.
func (s *Store) SetSessionStatus(ctx context.Context, account string, version int64, status, detail string, now time.Time) (tell bool, err error) {
	if !validStatus(status) {
		return false, fmt.Errorf("unknown session status %q", status)
	}
	if !buyer.TextOK(detail, 200) {
		detail = ""
	}
	if version == 0 {
		n, err := s.Queries.InsertMarktplaatsSession(ctx, db.InsertMarktplaatsSessionParams{UserID: account, Status: status, Detail: detail, Now: now})
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, ErrSessionChanged
		}
		return status != SessionOK, nil
	}
	rows, err := s.Queries.UpdateMarktplaatsSessionStatus(ctx, db.UpdateMarktplaatsSessionStatusParams{UserID: account, Version: version, Status: status, Detail: detail, Now: now})
	if err != nil {
		return false, err
	}
	if len(rows) == 0 {
		return false, ErrSessionChanged
	}
	return status != SessionOK && rows[0].NotifiedAt == nil, nil
}

// SessionNotified records that the user was told of the session at version.
func (s *Store) SessionNotified(ctx context.Context, account string, version int64, now time.Time) error {
	return s.Queries.MarkMarktplaatsSessionNotified(ctx, db.MarkMarktplaatsSessionNotifiedParams{UserID: account, Version: version, Now: now})
}

// LiftRateLimits sets every session rate limited for pause or longer ok
// again.
func (s *Store) LiftRateLimits(ctx context.Context, now time.Time, pause time.Duration) error {
	_, err := s.Queries.LiftRateLimits(ctx, db.LiftRateLimitsParams{Now: now, Since: now.Add(-pause)})
	return err
}

func validStatus(status string) bool { return slices.Contains(SessionStatuses, status) }

// ReleaseAction hands a claimed action back unsent, for the next claim to
// send as new. Only for an action that surely didn't go out: one that may
// have stays sending, so the next claim is Unsure and reads first.
func (s *Store) ReleaseAction(ctx context.Context, id, claimID string, retryAt time.Time, counted bool) error {
	n, err := s.Queries.ReleaseBuyerAction(ctx, db.ReleaseBuyerActionParams{ID: id, ClaimID: &claimID, RetryAt: retryAt, Counted: counted})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrActionClaimLost
	}
	return nil
}

// SetConversation records the negotiation's chat on Marktplaats.
func (s *Store) SetConversation(ctx context.Context, account, negotiation, conversation string) error {
	if conversation == "" || !buyer.TextOK(conversation, 200) {
		return fmt.Errorf("%w: a conversation ID of at most 200 characters", buyer.ErrInvalidStep)
	}
	return s.Queries.SetNegotiationConversation(ctx, db.SetNegotiationConversationParams{ConversationID: &conversation, ID: negotiation, UserID: account})
}

// ChatToRead is an open negotiation the inbox reader looks at.
type ChatToRead struct {
	NegotiationID, Account, ItemID, ConversationID string
	// OwnUserID is the account's Marktplaats user ID, "" while unknown.
	OwnUserID string
	// HasBid is true when a bid of it went out.
	HasBid bool
	// SessionVersion is the account's session version, for a stop.
	SessionVersion int64
	// Since is when the negotiation started: older messages aren't its.
	Since time.Time
}

// ChatsToRead lists the open negotiations of accounts whose session is ok,
// by account.
func (s *Store) ChatsToRead(ctx context.Context) ([]ChatToRead, error) {
	rows, err := s.Queries.BuyerChatsToRead(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ChatToRead, 0, len(rows))
	for _, r := range rows {
		out = append(out, ChatToRead{NegotiationID: r.ID, Account: r.UserID, ItemID: r.ItemID, ConversationID: valueOf(r.ConversationID), OwnUserID: r.MpUserID, HasBid: r.HasBid, SessionVersion: r.Version, Since: r.CreatedAt})
	}
	return out, nil
}

// ParkAction keeps a claimed action sending until until, without counting
// the claim: one that may have gone out waits for the session's next day of
// requests (#74), and is read back then as before.
func (s *Store) ParkAction(ctx context.Context, id, claimID string, until time.Time) error {
	n, err := s.Queries.ParkBuyerAction(ctx, db.ParkBuyerActionParams{ID: id, ClaimID: &claimID, Until: until})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrActionClaimLost
	}
	return nil
}

// PlaceMarktplaatsSession is where an account's Marktplaats session is
// sealed; the account's ID is bound in (sessionPlace), so one row can't be
// opened as another's.
const PlaceMarktplaatsSession = "marktplaats_sessions.sealed"

// ReasonMarktplaatsDisconnected: the account's Marktplaats session was
// disconnected, by the user or with its admin rights.
const ReasonMarktplaatsDisconnected = "marktplaats_disconnected"

func sessionPlace(user string) string { return PlaceMarktplaatsSession + ":" + user }

// The Store is the session.Store of the AI buyer's sessions.
var _ session.Store = (*Store)(nil)

func (s *Store) sealSession(user string, st session.State) ([]byte, error) {
	plain, err := st.Marshal()
	if err != nil {
		return nil, err
	}
	return s.Keys.Seal(sessionPlace(user), plain)
}

func (s *Store) openSession(user string, sealed []byte) (session.State, error) {
	plain, err := s.Keys.Open(sessionPlace(user), sealed)
	if err != nil {
		return session.State{}, err
	}
	return session.UnmarshalState(plain)
}

// LoadSession returns the account's session, opened.
func (s *Store) LoadSession(ctx context.Context, user string) (session.Record, error) {
	return s.loadSession(ctx, s.Queries, user)
}

// loadSession is LoadSession on q. A row without a session is needs_login,
// whatever its status says. A session this server's keys don't open is
// dropped as needs_login, so the account is asked to connect again instead
// of failing every action.
func (s *Store) loadSession(ctx context.Context, q *db.Queries, user string) (session.Record, error) {
	row, err := q.MarktplaatsSession(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return session.Record{}, session.ErrNoSession
	}
	if err != nil {
		return session.Record{}, err
	}
	rec := session.Record{Status: session.Status(row.Status), Version: row.Version}
	if row.ConnectedAt != nil {
		rec.Connection = *row.ConnectedAt
	}
	if row.Sealed == nil {
		if rec.Status.Err() == nil || rec.Status == session.StatusChallenged || rec.Status == session.StatusRateLimited {
			rec.Status = session.StatusNeedsLogin
		}
		return rec, nil
	}
	if rec.State, err = s.openSession(user, row.Sealed); err != nil {
		if errors.Is(err, secrets.ErrNoKey) {
			return session.Record{}, err
		}
		slog.Error(openFailure(err, row.Sealed)+": "+PlaceMarktplaatsSession+", asking for a new login", "user", user)
		rows, uerr := q.UpdateMarktplaatsSessionStatus(ctx, db.UpdateMarktplaatsSessionStatusParams{
			Status: string(session.StatusNeedsLogin), Detail: session.DetailUnreadable, Now: time.Now(), UserID: user, Version: row.Version,
		})
		if uerr != nil {
			return session.Record{}, uerr
		}
		rec.State = session.State{}
		rec.Status = session.StatusNeedsLogin
		if len(rows) == 1 {
			rec.Version = rows[0].Version
		}
		return rec, nil
	}
	return rec, nil
}

// SaveSession stores a session after requests, unless the row changed since
// version or went.
func (s *Store) SaveSession(ctx context.Context, user string, version int64, st session.State, now time.Time) (int64, error) {
	return s.saveSession(ctx, s.Queries, user, version, st, now)
}

func (s *Store) saveSession(ctx context.Context, q *db.Queries, user string, version int64, st session.State, now time.Time) (int64, error) {
	sealed, err := s.sealSession(user, st)
	if err != nil {
		return 0, err
	}
	v, err := q.SaveMarktplaatsSessionState(ctx, db.SaveMarktplaatsSessionStateParams{Sealed: sealed, Now: now, UserID: user, Version: version})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, session.ErrConflict
	}
	return v, err
}

// SaveSessionStatus is SetSessionStatus for the session package: it returns
// the new version, and session.ErrConflict when the row changed or went.
func (s *Store) SaveSessionStatus(ctx context.Context, user string, version int64, status session.Status, detail string, now time.Time) (int64, error) {
	return saveSessionStatus(ctx, s.Queries, user, version, status, detail, now)
}

func saveSessionStatus(ctx context.Context, q *db.Queries, user string, version int64, status session.Status, detail string, now time.Time) (int64, error) {
	if !status.Valid() {
		return 0, fmt.Errorf("marktplaats session: unknown status %q", status)
	}
	rows, err := q.UpdateMarktplaatsSessionStatus(ctx, db.UpdateMarktplaatsSessionStatusParams{
		Status: string(status), Detail: detail, Now: now, UserID: user, Version: version,
	})
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, session.ErrConflict
	}
	return rows[0].Version, nil
}

// ReserveSessionRequest counts one request of the account's session on the
// Dutch day of now, before it goes out: session.ErrDayCap when dayCap (0:
// none) is reached, session.ErrConflict when connection went or was replaced.
func (s *Store) ReserveSessionRequest(ctx context.Context, user string, connection time.Time, dayCap int, now time.Time) error {
	return reserveSessionRequest(ctx, s.Queries, user, connection, dayCap, now)
}

func reserveSessionRequest(ctx context.Context, q *db.Queries, user string, connection time.Time, dayCap int, now time.Time) error {
	_, err := q.ReserveMarktplaatsSessionRequest(ctx, db.ReserveMarktplaatsSessionRequestParams{
		Today: session.Day(now), UserID: user, Connection: connection, DayCap: int32(max(0, min(dayCap, 1<<30))),
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	row, err := q.MarktplaatsSession(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (row.Sealed == nil || row.ConnectedAt == nil || !row.ConnectedAt.Equal(connection)) {
		return session.ErrConflict
	}
	if err != nil {
		return err
	}
	return session.ErrDayCap
}

// LockSession holds the account's session, across web copies, on a
// connection of its own that also does the request's reads and writes: one
// connection per request under way.
func (s *Store) LockSession(ctx context.Context, user string) (session.Locked, error) {
	conn, err := s.DB.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	q := db.New(conn)
	if err := q.LockMarktplaatsSession(ctx, user); err != nil {
		conn.Release()
		return nil, err
	}
	return &lockedSession{s: s, q: q, user: user, unlock: func() {
		if err := q.UnlockMarktplaatsSession(context.WithoutCancel(ctx), user); err != nil {
			// The lock goes with the connection, so do not reuse it.
			conn.Conn().Close(context.WithoutCancel(ctx))
		}
		conn.Release()
	}}, nil
}

type lockedSession struct {
	s      *Store
	q      *db.Queries
	user   string
	unlock func()
}

func (l *lockedSession) Load(ctx context.Context) (session.Record, error) {
	return l.s.loadSession(ctx, l.q, l.user)
}

func (l *lockedSession) Save(ctx context.Context, version int64, st session.State, now time.Time) (int64, error) {
	return l.s.saveSession(ctx, l.q, l.user, version, st, now)
}

func (l *lockedSession) SaveStatus(ctx context.Context, version int64, status session.Status, detail string, now time.Time) (int64, error) {
	return saveSessionStatus(ctx, l.q, l.user, version, status, detail, now)
}

func (l *lockedSession) Reserve(ctx context.Context, connection time.Time, dayCap int, now time.Time) error {
	return reserveSessionRequest(ctx, l.q, l.user, connection, dayCap, now)
}

func (l *lockedSession) Unlock() { l.unlock() }

// SessionsToKeepAlive lists usable sessions nothing used since before.
func (s *Store) SessionsToKeepAlive(ctx context.Context, before time.Time) ([]string, error) {
	return s.Queries.MarktplaatsSessionsToKeepAlive(ctx, &before)
}

// ConnectSession stores a new session for the account, replacing one it had.
// Only an active admin account gets one (#74). It waits for a request under
// way on the account's session, and holds the account against a role change
// or a delete meanwhile.
func (s *Store) ConnectSession(ctx context.Context, user string, st session.State, now time.Time) error {
	if !s.SessionLive {
		return session.ErrOff
	}
	sealed, err := s.sealSession(user, st)
	if err != nil {
		return err
	}
	return s.InTx(ctx, func(q *db.Queries) error {
		account, err := q.UserForSessionConnect(ctx, user)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotAdmin
		}
		if err != nil {
			return err
		}
		if account.Role != RoleAdmin || account.Deleted || account.Blocked {
			return ErrNotAdmin
		}
		if err := q.LockMarktplaatsSessionTx(ctx, user); err != nil {
			return err
		}
		_, err = q.ConnectMarktplaatsSession(ctx, db.ConnectMarktplaatsSessionParams{UserID: user, Sealed: sealed, Now: now})
		return err
	})
}

// DisconnectSession forgets the account's session and stops its open
// negotiations. It reports whether there was one; without one nothing
// changes. It waits for a request under way on the session to end, so none
// goes out after it.
func (s *Store) DisconnectSession(ctx context.Context, user string, now time.Time) (bool, error) {
	var deleted bool
	err := s.InTx(ctx, func(q *db.Queries) error {
		var err error
		deleted, err = disconnectSession(ctx, q, user, now)
		return err
	})
	return deleted, err
}

// disconnectSession is DisconnectSession in the caller's transaction.
func disconnectSession(ctx context.Context, q *db.Queries, user string, now time.Time) (bool, error) {
	if err := q.LockMarktplaatsSessionTx(ctx, user); err != nil {
		return false, err
	}
	_, err := q.DisconnectMarktplaatsSession(ctx, db.DisconnectMarktplaatsSessionParams{UserID: user, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, stopNegotiations(ctx, q, user, ReasonMarktplaatsDisconnected, now)
}

// deleteSession drops the account's session row with the account, after a
// request under way on it.
func deleteSession(ctx context.Context, q *db.Queries, user string) error {
	if err := q.LockMarktplaatsSessionTx(ctx, user); err != nil {
		return err
	}
	_, err := q.DeleteMarktplaatsSession(ctx, user)
	return err
}

// SessionView is what the account's own pages show of its session: never the
// session itself.
type SessionView struct {
	Status      session.Status `json:"status"`
	Detail      string         `json:"detail"`
	ConnectedAt *time.Time     `json:"connected_at"`
	StatusAt    time.Time      `json:"status_at"`
	UsedAt      *time.Time     `json:"used_at"`
}

// SessionView returns the account's session as its pages show it; ok false
// when it has none connected (no row, one #75 made alone, or a disconnected
// one).
func (s *Store) SessionView(ctx context.Context, user string) (SessionView, bool, error) {
	row, err := s.Queries.MarktplaatsSession(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionView{}, false, nil
	}
	if err != nil {
		return SessionView{}, false, err
	}
	if row.Sealed == nil {
		return SessionView{}, false, nil
	}
	return SessionView{Status: session.Status(row.Status), Detail: row.Detail, ConnectedAt: row.ConnectedAt,
		StatusAt: row.StatusAt, UsedAt: row.UsedAt}, true, nil
}

// WithSessionKeeperLock runs fn unless another web copy keeps the sessions
// alive now.
func (s *Store) WithSessionKeeperLock(ctx context.Context, fn func() error) (bool, error) {
	return s.withConnectionLock(ctx, (*db.Queries).TryLockSessionKeeper, (*db.Queries).UnlockSessionKeeper, fn)
}

// checkSessions logs each session this server's keys don't open. It stops
// nothing: the account connects again.
func (s *Store) checkSessions(ctx context.Context) error {
	rows, err := s.Queries.MarktplaatsSessionsSealed(ctx)
	if err != nil {
		return fmt.Errorf("read the marktplaats sessions: %w", err)
	}
	for _, r := range rows {
		if _, err := s.Keys.Open(sessionPlace(r.UserID), r.Sealed); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return err
			}
			slog.Error(openFailure(err, r.Sealed)+": "+PlaceMarktplaatsSession, "user", r.UserID)
		}
	}
	return nil
}

// resealSessions seals every session with the current key, one row and
// transaction at a time. A session that doesn't open is listed and left.
func (s *Store) resealSessions(ctx context.Context) ([]Resealed, error) {
	ids, err := s.Queries.MarktplaatsSessionIDs(ctx)
	if err != nil {
		return nil, err
	}
	var out []Resealed
	for _, id := range ids {
		r := Resealed{Place: sessionPlace(id), State: ResealNone}
		err := s.InTx(ctx, func(q *db.Queries) error {
			sealed, err := q.MarktplaatsSessionSealedForUpdate(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && sealed == nil) {
				return nil
			}
			if err != nil {
				return err
			}
			r.Was = secrets.KeyID(sealed)
			plain, err := s.Keys.Open(sessionPlace(id), sealed)
			if errors.Is(err, secrets.ErrNoKey) {
				return err
			}
			if err != nil {
				r.State = ResealUnreadable
				return nil
			}
			if r.Was == s.Keys.CurrentID() {
				r.State = ResealCurrent
				return nil
			}
			fresh, err := s.Keys.Seal(sessionPlace(id), plain)
			if err != nil {
				return err
			}
			r.State = ResealDone
			return q.ResealMarktplaatsSession(ctx, db.ResealMarktplaatsSessionParams{Sealed: fresh, UserID: id})
		})
		if err != nil {
			return nil, fmt.Errorf("reseal a marktplaats session: %w", err)
		}
		out = append(out, r)
	}
	return out, nil
}

// sessionsReadable reports false when any stored session doesn't open with
// this server's keys; no entry when there is none.
func (s *Store) sessionsReadable(ctx context.Context, out map[string]bool) error {
	rows, err := s.Queries.MarktplaatsSessionsSealed(ctx)
	if err != nil || len(rows) == 0 {
		return err
	}
	readable := true
	for _, r := range rows {
		if _, err := s.Keys.Open(sessionPlace(r.UserID), r.Sealed); err != nil {
			if errors.Is(err, secrets.ErrNoKey) {
				return err
			}
			readable = false
		}
	}
	out[PlaceMarktplaatsSession] = readable
	return nil
}
