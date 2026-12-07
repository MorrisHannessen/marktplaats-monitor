package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// An AI agent's way in (#158): a key, or an app let in with OAuth (a grant).
// What an agent sets up that outlives its request, a Telegram link code, is
// made only while that way in still works, in the transaction that holds the
// watches lock. A revoke of a key or grant, and the clean-ups of #107, hold
// that lock too and retire the account's open link codes, so a code is either
// made first and retired, or not made at all. (A chat linked with such a code
// before the revoke stays linked: the owner unlinks it on the dashboard.) The
// lock is global, but revokes are rare. DeleteOldOAuth's sweep takes no lock:
// it deletes only grants without a working token, which make no code.
// A revoke retires the browser's open code too: open the sheet again for a
// new one.

// ErrAgentAccessEnded: the key or app the agent came with was revoked or
// ended while its request ran, or the request carried none.
var ErrAgentAccessEnded = i18n.E("mcp.access_ended")

// AgentCred is the key or the app (OAuth grant) an agent's request came with.
// Exactly one is set.
type AgentCred struct {
	KeyID   string
	GrantID string
}

// agentAccessWorks refuses unless cred still works for user. The caller holds
// the watches lock.
func agentAccessWorks(ctx context.Context, q *db.Queries, user string, cred AgentCred) error {
	var works bool
	var err error
	switch {
	case cred.KeyID != "" && cred.GrantID == "":
		works, err = q.AgentKeyWorks(ctx, db.AgentKeyWorksParams{KeyID: cred.KeyID, UserID: user})
	case cred.GrantID != "" && cred.KeyID == "":
		works, err = q.AgentGrantWorks(ctx, db.AgentGrantWorksParams{GrantID: cred.GrantID, UserID: user})
	}
	if err != nil {
		return err
	}
	if !works {
		return ErrAgentAccessEnded
	}
	return nil
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// RevokeMCPKey ends one of user's keys, and the Telegram link codes it could
// have made. false: user has no such key.
func (s *Store) RevokeMCPKey(ctx context.Context, user, id string, now time.Time) (bool, error) {
	var found bool
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		n, err := q.DeleteMCPKey(ctx, db.DeleteMCPKeyParams{ID: id, UserID: user})
		if err != nil || n == 0 {
			return err
		}
		found = true
		return q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UserID: user, UsedAt: &now})
	})
	return found, err
}

// RevokeOAuthGrant ends an app user let in (Ontkoppelen), like RevokeMCPKey.
func (s *Store) RevokeOAuthGrant(ctx context.Context, user, id string, now time.Time) (bool, error) {
	var found bool
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		n, err := q.DeleteUserOAuthGrant(ctx, db.DeleteUserOAuthGrantParams{ID: id, UserID: user})
		if err != nil || n == 0 {
			return err
		}
		found = true
		return q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UserID: user, UsedAt: &now})
	})
	return found, err
}

// DropOAuthGrant ends a grant whatever its account (a reused code or token,
// the client's revoke), like RevokeMCPKey. A grant that is gone already is no
// error.
func (s *Store) DropOAuthGrant(ctx context.Context, id string, now time.Time) error {
	return s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		user, err := q.DeleteOAuthGrant(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UserID: user, UsedAt: &now})
	})
}
