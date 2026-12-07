package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/db"
)

// A role changes only through the make-admin and remove-admin commands, which
// sign in with the migrate login: the web app's login has no UPDATE on the
// column (00004_roles.sql). Both hold the lock on the watch limits for their
// whole transaction, so they take turns with each other and with a save of a
// watch's settings.

var (
	ErrNoAccount = errors.New("no account with this email; sign up first at /account-maken")
	ErrLastAdmin = errors.New("this is the last admin; make another account admin first")
)

// uniqueViolation is the Postgres error for a duplicate key.
const uniqueViolation = "23505"

// MadeAdmin says what MakeAdmin did.
type MadeAdmin struct {
	Email    string
	SignedUp time.Time
	// The account already was an admin.
	AlreadyAdmin bool
	// What it got from the old owner login.
	Products, PriceChecks int64
	// Its Telegram chat was unlinked: a key may have linked it while the account
	// was a normal one, and an admin's chat says yes for the AI buyer (#93).
	TelegramUnlinked bool
}

// MakeAdmin makes the account an admin. Rows that still belong to the old owner
// login move to it in the same transaction, so the first admin gets the old
// products and price checks, and a later one finds none left.
func MakeAdmin(ctx context.Context, pool *pgxpool.Pool, email string) (MadeAdmin, error) {
	var out MadeAdmin
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.LockWatchLimits(ctx); err != nil {
			return err
		}
		user, err := q.UserByEmail(ctx, strings.TrimSpace(email))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAccount
		}
		if err != nil {
			return err
		}
		if user.DeletedAt != nil {
			return errors.New("this account is deleted; its owner can restore it by signing in")
		}
		// An admin can't be blocked: the account is unblocked first.
		if user.BlockedAt != nil {
			return errors.New("this account is blocked; unblock it on the admin page first")
		}
		out = MadeAdmin{Email: user.Email, SignedUp: user.CreatedAt, AlreadyAdmin: user.Role == RoleAdmin}
		if err = q.SetUserRole(ctx, db.SetUserRoleParams{ID: user.ID, Role: RoleAdmin}); err != nil {
			return err
		}
		if err = q.DeleteOwnerSessions(ctx); err != nil {
			return err
		}
		// A reset link asked for with the form must not work for an admin
		// (#16). ConfirmReset checks the role too; this ends the link at once.
		if err = q.DeleteUserPasswordResets(ctx, user.ID); err != nil {
			return err
		}
		// An admin may use the AI buyer, whose Telegram only a browser session
		// may link (#93). A code an MCP key made before must not link it now,
		// and a chat linked before is unlinked, to be linked again on the
		// dashboard.
		now := time.Now()
		if err = q.RetireLinkCodes(ctx, db.RetireLinkCodesParams{UserID: user.ID, UsedAt: &now}); err != nil {
			return err
		}
		if !out.AlreadyAdmin {
			_, err := q.TelegramChatOfUser(ctx, user.ID)
			if err == nil {
				if err = unlinkTelegram(ctx, q, user.ID, now); err != nil {
					return err
				}
				out.TelegramUnlinked = true
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if out.Products, err = q.ClaimOwnerWatches(ctx, &user.ID); err != nil {
			return err
		}
		out.PriceChecks, err = q.ClaimOwnerSearchJobs(ctx, &user.ID)
		// An account may have one open price check, and the owner has one too.
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == uniqueViolation {
			return errors.New("a price check is running; wait a minute and run this again")
		}
		return err
	})
	if err != nil {
		return MadeAdmin{}, err
	}
	return out, nil
}

// RemovedAdmin says what RemoveAdmin did.
type RemovedAdmin struct {
	Email string
	// The account was no admin, so nothing changed.
	NotAdmin bool
	// The products it keeps; nothing is archived for it.
	Products int64
	// How many of its products lost message drafts.
	DraftsOff int64
	// Its Marktplaats session was disconnected, and its negotiations stopped.
	SessionDisconnected bool
}

// RemoveAdmin makes an admin a normal user, unless it is the last admin. A normal
// account gets no message drafts, which use the shared Marktplaats account, and
// the scrapers go by a watch's settings, not its owner's role, so those are turned
// off here and the open ones cancelled. The account keeps its alerts: the chat they
// go to is its own.
func RemoveAdmin(ctx context.Context, pool *pgxpool.Pool, email string) (RemovedAdmin, error) {
	var out RemovedAdmin
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.LockWatchLimits(ctx); err != nil {
			return err
		}
		user, err := q.UserByEmail(ctx, strings.TrimSpace(email))
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("no account with this email")
		}
		if err != nil {
			return err
		}
		out = RemovedAdmin{Email: user.Email, NotAdmin: user.Role != RoleAdmin}
		if out.NotAdmin {
			return nil
		}
		admins, err := q.CountAdmins(ctx)
		if err != nil {
			return err
		}
		if admins <= 1 {
			return ErrLastAdmin
		}
		if err = q.SetUserRole(ctx, db.SetUserRoleParams{ID: user.ID, Role: RoleUser}); err != nil {
			return err
		}
		// Only an admin has a Marktplaats session (#74).
		if out.SessionDisconnected, err = disconnectSession(ctx, q, user.ID, time.Now()); err != nil {
			return err
		}
		if out.DraftsOff, err = q.CountDraftWatches(ctx, &user.ID); err != nil {
			return err
		}
		watches, err := q.RevokeMessageDrafts(ctx, &user.ID)
		if err != nil {
			return err
		}
		for _, watch := range watches {
			if err = q.CancelWatchDrafts(ctx, db.CancelWatchDraftsParams{WatchID: watch, Reason: "Geen beheerder meer"}); err != nil {
				return err
			}
		}
		out.Products, err = q.CountUserWatches(ctx, &user.ID)
		return err
	})
	if err != nil {
		return RemovedAdmin{}, err
	}
	return out, nil
}
