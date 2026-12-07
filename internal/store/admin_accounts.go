package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The admin page for accounts. An admin sees every account and the sign-ups
// waiting for their code, and can do four things to another account: sign it
// out everywhere, send it a reset link, block or unblock it, and delete it.
// Nothing here changes a role: that stays with make-admin and remove-admin on
// the server (roles.go). Every action holds the watches' lock, which those
// commands hold too, so the roles it checks can't change under it, then the
// admin's own row, then the account's row, in the order DeleteAccount takes
// them. Under those locks it checks again that the admin is still one and
// that their session still works: a request that started before remove-admin,
// a reset or "sign out everywhere" can't act after it. Admin actions take
// turns on the watches' lock, so two of them never wait for each other's rows.

// AdminAction is what an admin does to another account. Its name is the last
// part of the action's route.
type AdminAction string

const (
	AdminSignOut AdminAction = "sign-out"
	AdminReset   AdminAction = "reset"
	AdminBlock   AdminAction = "block"
	AdminUnblock AdminAction = "unblock"
	AdminDelete  AdminAction = "delete"
)

// AdminActions is every action.
var AdminActions = []AdminAction{AdminSignOut, AdminReset, AdminBlock, AdminUnblock, AdminDelete}

var (
	// ErrNotAdmin is an action of an account that stopped being an admin
	// (remove-admin) while the request ran.
	ErrNotAdmin      = i18n.E("web.admin_only")
	ErrAdminNotFound = i18n.E("admin.not_found")
	// An admin uses the account page for their own account.
	ErrAdminSelf = i18n.E("admin.self")
	// Another admin can be signed out, nothing more: remove-admin comes first.
	ErrAdminTargetAdmin   = i18n.E("admin.target_admin")
	ErrAdminTargetDeleted = i18n.E("admin.target_deleted")
	// A blocked account gets no reset link: it couldn't sign in with it.
	ErrAdminTargetBlocked = i18n.E("admin.target_blocked")
	// The account got ResetEmailsPerHour reset emails in the last hour, from
	// the form or the admin page.
	ErrAdminResetRecent = i18n.E("admin.reset_recent", ResetEmailsPerHour)
)

// AdminAccount is an account as the admin page shows it. Times are Unix
// milliseconds; null is never.
type AdminAccount struct {
	ID       string    `json:"id"`
	Email    string    `json:"email"`
	Role     string    `json:"role"`
	Language i18n.Lang `json:"language"`
	// You is the admin who asks.
	You          bool   `json:"you"`
	CreatedMS    int64  `json:"created_ms"`
	LastSignInMS *int64 `json:"last_sign_in_ms"`
	// Products is how many products the account follows, archived ones left
	// out; ActiveProducts how many of them are switched on. A blocked
	// account's are not checked, whatever their switch says.
	Products       int64 `json:"products"`
	ActiveProducts int64 `json:"active_products"`
	// Sessions is how many of its sessions still work.
	Sessions  int64  `json:"sessions"`
	BlockedMS *int64 `json:"blocked_ms"`
	DeletedMS *int64 `json:"deleted_ms"`
	// PendingEmail is a new address waiting for its link.
	PendingEmail *string `json:"pending_email"`
}

// WaitingSignup is a sign-up waiting for its code or link (#18).
type WaitingSignup struct {
	Email     string `json:"email"`
	StartedMS int64  `json:"started_ms"`
	ExpiresMS int64  `json:"expires_ms"`
}

// AdminOverview is the admin page's list.
type AdminOverview struct {
	Accounts       []AdminAccount  `json:"accounts"`
	PendingSignups []WaitingSignup `json:"pending_signups"`
}

func msOrNil(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

func adminAccount(row db.AdminAccountsRow, admin string) AdminAccount {
	out := AdminAccount{
		ID: row.ID, Email: row.Email, Role: row.Role, Language: parseLang(row.Language), You: row.ID == admin,
		CreatedMS: row.CreatedAt.UnixMilli(), LastSignInMS: msOrNil(row.LastSignInAt),
		Products: row.Products, ActiveProducts: row.ActiveProducts, Sessions: row.Sessions,
		BlockedMS: msOrNil(row.BlockedAt), DeletedMS: msOrNil(row.DeletedAt),
	}
	if row.PendingEmail != "" {
		out.PendingEmail = &row.PendingEmail
	}
	return out
}

// AdminAccounts lists every account, newest first, and the sign-ups waiting
// for their code, newest first. admin is the account that asks.
func (s *Store) AdminAccounts(ctx context.Context, admin string, now time.Time) (AdminOverview, error) {
	rows, err := s.Queries.AdminAccounts(ctx, db.AdminAccountsParams{Now: now})
	if err != nil {
		return AdminOverview{}, err
	}
	signups, err := s.Queries.AdminPendingSignups(ctx, now)
	if err != nil {
		return AdminOverview{}, err
	}
	out := AdminOverview{Accounts: make([]AdminAccount, 0, len(rows)), PendingSignups: make([]WaitingSignup, 0, len(signups))}
	for _, row := range rows {
		out.Accounts = append(out.Accounts, adminAccount(row, admin))
	}
	for _, row := range signups {
		out.PendingSignups = append(out.PendingSignups, WaitingSignup{Email: row.Email, StartedMS: row.CreatedAt.UnixMilli(), ExpiresMS: row.ExpiresAt.UnixMilli()})
	}
	return out, nil
}

// AdminAccount is the account id as AdminAccounts lists it.
func (s *Store) AdminAccount(ctx context.Context, admin, id string, now time.Time) (AdminAccount, error) {
	rows, err := s.Queries.AdminAccounts(ctx, db.AdminAccountsParams{Now: now, ID: &id})
	if err != nil {
		return AdminAccount{}, err
	}
	if len(rows) == 0 {
		return AdminAccount{}, ErrAdminNotFound
	}
	return adminAccount(rows[0], admin), nil
}

// refuse says why admin may not do action to account, or nil.
func refuse(admin string, account db.LockAccountRow, action AdminAction) error {
	if account.ID == admin {
		return ErrAdminSelf
	}
	if action == AdminUnblock {
		// Every other account, deleted ones too, so their owner can restore
		// them by signing in. An admin is never blocked: nothing to do.
		return nil
	}
	if account.Role == RoleAdmin && action != AdminSignOut {
		return ErrAdminTargetAdmin
	}
	if account.DeletedAt != nil {
		return ErrAdminTargetDeleted
	}
	if action == AdminReset && account.BlockedAt != nil {
		return ErrAdminTargetBlocked
	}
	return nil
}

// CheckAdminAction says whether admin may do action to the account target,
// as AdminAction will, without changing anything: a delete asks for the
// admin's password only when it can go ahead.
func (s *Store) CheckAdminAction(ctx context.Context, admin, target string, action AdminAction) error {
	u, err := s.Queries.UserByID(ctx, target)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAdminNotFound
	}
	if err != nil {
		return err
	}
	return refuse(admin, db.LockAccountRow{ID: u.ID, Role: u.Role, DeletedAt: u.DeletedAt, BlockedAt: u.BlockedAt}, action)
}

// AdminAction does action to the account target for the admin admin, in one
// transaction. Signing out deletes every session of the account; a reset
// queues the email the form sends, within the form's limit, and is ErrMailOff
// while email is off; a block and an unblock send nothing; a delete is
// DeleteAccount's, whose password the caller checked: the admin's own. session is the hash of the admin's session token
// for this request: an admin whose session ended, or who is no admin any
// more, gets ErrSessionEnded or ErrNotAdmin and nothing changes. site is
// APP_URL, for the emails' links.
func (s *Store) AdminAction(ctx context.Context, admin string, session []byte, target string, action AdminAction, site string, now time.Time) error {
	var chat UnlinkedChat
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		// The role as it is now: remove-admin waits for the watches' lock.
		me, err := lockSession(ctx, q, admin, session, now)
		if err != nil {
			return err
		}
		if me.Role != RoleAdmin {
			return ErrNotAdmin
		}
		account, err := q.LockAccount(ctx, target)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAdminNotFound
		}
		if err != nil {
			return err
		}
		if err := refuse(admin, account, action); err != nil {
			return err
		}
		switch action {
		case AdminSignOut:
			if err := q.DeleteUserSessions(ctx, &account.ID); err != nil {
				return err
			}
			// The keys, apps and Telegram link too (#107), and an address
			// waiting for its link: the owner starts clean.
			if chat, err = endAgentsAndChat(ctx, q, account.ID, now); err != nil {
				return err
			}
			return endEmailChanges(ctx, q, account.ID, now)
		case AdminReset:
			limited, err := resetLimited(ctx, q, account.ID, now)
			if err != nil {
				return err
			}
			if limited {
				return ErrAdminResetRecent
			}
			return s.sendReset(ctx, q, MailAccount, account.ID, account.Email, parseLang(account.Language), site, now)
		case AdminBlock:
			return blockAccount(ctx, q, account.ID, now)
		case AdminUnblock:
			return q.UnblockUser(ctx, account.ID)
		case AdminDelete:
			return s.deleteAccount(ctx, q, account, true, site, now)
		}
		return fmt.Errorf("unknown admin action %q", action)
	})
	if err == nil {
		s.tellUnlinked(ctx, chat)
	}
	return err
}

// blockAccount blocks an account whose row the caller holds: it can't sign
// in, every way in ends (endAccess) and its open price checks fail. Its
// products keep their settings, switched on or off, but the scrapers and the
// alert sender leave a blocked account's out (PickWatch, WatchDue and
// WatchesWithPendingAlerts), so they aren't checked and send nothing until
// it is unblocked. A check that runs now throws its results away, and the
// alerts waiting now are cancelled, so an unblock doesn't send old ones.
func blockAccount(ctx context.Context, q *db.Queries, user string, now time.Time) error {
	if err := q.BlockUser(ctx, db.BlockUserParams{ID: user, Now: &now}); err != nil {
		return err
	}
	if err := q.HoldUserWatches(ctx, &user); err != nil {
		return err
	}
	if err := q.CancelPendingAlertsOfUser(ctx, db.CancelPendingAlertsOfUserParams{UserID: &user, FinishedAt: &now}); err != nil {
		return err
	}
	if err := q.FailUserPriceChecks(ctx, db.FailUserPriceChecksParams{UserID: &user, Error: NoteOf(ErrAccountBlocked)}); err != nil {
		return err
	}
	return endAccess(ctx, q, user, now)
}
