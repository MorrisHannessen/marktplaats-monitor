package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// The account page (#17): change the password, sign out everywhere, change the
// email address with a link (and undo that from the old address), and delete
// the account softly, so signing in can restore it. Every action that changes
// an account locks its users row first, then its links, like the reset (#16).
// The actions of a signed-in account check under that lock that their session
// still works, so one that started before a reset, a delete or "sign out
// everywhere" in another browser can't act after it.
const (
	// EmailChangesPerHour is how many change links an account may ask for in
	// an hour, replaced ones included.
	EmailChangesPerHour = 3
	// emailChangeLifetime is how long a link to the new address works.
	emailChangeLifetime = 24 * time.Hour
	// undoLifetime is how long the old address may change it back.
	undoLifetime = 7 * 24 * time.Hour
	// accountEmailLifetime is how long the page's emails may wait in the
	// outbox: after a day they say nothing new.
	accountEmailLifetime = 24 * time.Hour
)

var (
	ErrWrongPassword    = i18n.E("account.wrong_password")
	ErrPasswordRule     = i18n.E("account.password_rule")
	ErrSameEmail        = i18n.E("account.same_email")
	ErrEmailChangeLimit = i18n.E("account.email_change_limit")
	ErrNoPendingEmail   = i18n.E("account.no_pending_email")
	ErrAdminOnServer    = i18n.E("account.admin_on_server")
	ErrEmailLinkInvalid = i18n.E("account.email_link_invalid")
	ErrUndoLinkInvalid  = i18n.E("account.undo_link_invalid")
	ErrEmailTaken       = i18n.E("account.email_taken")
	ErrAccountDeleted   = i18n.E("account.deleted")
	// ErrRestoreExpired: the account was deleted more than RestoreWindow ago.
	ErrRestoreExpired = i18n.E("account.restore_expired")
	// ErrSessionEnded is a request whose session ended while it ran.
	ErrSessionEnded = i18n.E("web.signin_required")
)

// NewSession is the session an action starts for this browser, in its own
// transaction, after ending the others. Only the token's hash is stored.
type NewSession struct {
	Hash      []byte
	CreatedAt time.Time
	ExpiresAt time.Time
}

// lockSession locks an account's row and checks that session, the hash of
// this request's token, still works. Everything that ends sessions holds the
// same row.
func lockSession(ctx context.Context, q *db.Queries, user string, session []byte, now time.Time) (db.LockAccountRow, error) {
	account, err := q.LockAccount(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.LockAccountRow{}, ErrSessionEnded
	}
	if err != nil {
		return db.LockAccountRow{}, err
	}
	works, err := q.SessionWorks(ctx, db.SessionWorksParams{TokenHash: session, UserID: &user, Now: now})
	if err != nil {
		return db.LockAccountRow{}, err
	}
	if !works || account.DeletedAt != nil || account.BlockedAt != nil {
		return db.LockAccountRow{}, ErrSessionEnded
	}
	return account, nil
}

// replaceSessions ends every session of the account and starts next.
func replaceSessions(ctx context.Context, q *db.Queries, user string, next NewSession) error {
	if err := q.DeleteUserSessions(ctx, &user); err != nil {
		return err
	}
	return q.CreateSession(ctx, db.CreateSessionParams{TokenHash: next.Hash, UserID: &user, CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt})
}

// The purposes of email_tokens.
const (
	purposeChange = "change"
	purposeUndo   = "undo"
)

// PendingEmail is an address waiting for its confirmation link.
type PendingEmail struct {
	Email     string    `json:"email"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AccountDetails is what the account page shows.
type AccountDetails struct {
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	// The account's other sessions that still work, besides this request's.
	OtherSessions int64         `json:"other_sessions"`
	PendingEmail  *PendingEmail `json:"pending_email"`
	// False for an account made with a code (#33): it has no password of its
	// own yet, so the page offers to set one instead of changing it.
	PasswordSet bool `json:"password_set"`
}

// AccountDetails returns the account page's details for user, whose session
// this request has (session is its token's hash).
func (s *Store) AccountDetails(ctx context.Context, user string, session []byte, now time.Time) (AccountDetails, error) {
	u, err := s.Queries.UserByID(ctx, user)
	if err != nil {
		return AccountDetails{}, err
	}
	out := AccountDetails{Email: u.Email, Role: u.Role, CreatedAt: u.CreatedAt, PasswordSet: u.PasswordSet}
	if out.OtherSessions, err = s.Queries.CountOtherSessions(ctx, db.CountOtherSessionsParams{UserID: &user, TokenHash: session, Now: now}); err != nil {
		return AccountDetails{}, err
	}
	pending, err := s.Queries.PendingEmailChange(ctx, db.PendingEmailChangeParams{UserID: user, Now: now})
	if err == nil {
		out.PendingEmail = &PendingEmail{Email: pending.Email, ExpiresAt: pending.ExpiresAt}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return AccountDetails{}, err
	}
	return out, nil
}

// CheckPassword reports whether password is the account's. It takes as long
// for an account that doesn't exist.
func (s *Store) CheckPassword(ctx context.Context, user, password string) (bool, error) {
	u, err := s.Queries.UserByID(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) {
		hashPassword(password, dummySalt)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(hashPassword(password, u.Salt), u.PasswordHash) == 1, nil
}

// ChangePassword stores a new password from the account page: every session
// of the account ends and next starts for this browser, its reset links go,
// and so does an address waiting for its link (whoever asked for it knew the
// old password). Its AI keys, apps and Telegram link end too (#107). The
// "password changed" email says the other browsers were signed out. session
// is this request's: a reset that ran since the password was checked ended
// it, and wins.
func (s *Store) ChangePassword(ctx context.Context, user string, session []byte, p PasswordHash, next NewSession, site string, now time.Time) error {
	var chat UnlinkedChat
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		if err = SetPassword(ctx, q, user, p); err != nil {
			return err
		}
		if err = replaceSessions(ctx, q, user, next); err != nil {
			return err
		}
		// A key, app or chat set up with a stolen session stops working too.
		if chat, err = endAgentsAndChat(ctx, q, user, now); err != nil {
			return err
		}
		if err = endResets(ctx, q, user, now); err != nil {
			return err
		}
		if err = endEmailChanges(ctx, q, user, now); err != nil {
			return err
		}
		lang := parseLang(account.Language)
		message := mail.PasswordChanged(lang, account.Email, site, now, account.Role == RoleAdmin, true)
		return s.queueEmail(ctx, q, user, account.Email, mail.KindPasswordChanged, message, now, now.Add(accountEmailLifetime))
	})
	if err == nil {
		s.tellUnlinked(ctx, chat)
	}
	return err
}

// endResets ends an account's reset links and their waiting emails.
func endResets(ctx context.Context, q *db.Queries, user string, now time.Time) error {
	if err := q.DeleteUserPasswordResets(ctx, user); err != nil {
		return err
	}
	return q.CancelResetEmails(ctx, db.CancelResetEmailsParams{UserID: &user, Now: &now})
}

// EndSessions signs the account out everywhere and starts next for this
// browser, whose session must still work: a stolen cookie can't use this to
// come back after a reset ended it. Everything else a stolen session could
// have set up ends too (#107): AI keys, apps, the Telegram link and an
// address waiting for its link. next keeps this session's proof (reauth.go):
// signing out elsewhere proves nothing.
func (s *Store) EndSessions(ctx context.Context, user string, session []byte, next NewSession, now time.Time) error {
	var chat UnlinkedChat
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		if _, err := lockSession(ctx, q, user, session, now); err != nil {
			return err
		}
		proved, err := q.SessionReauthAt(ctx, session)
		if err != nil {
			return err
		}
		// The codes sent so far still count: signing out elsewhere doesn't
		// buy more emails. The code itself ends with the old session.
		code, err := q.LockReauthCode(ctx, session)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sent := err == nil
		if err = replaceSessions(ctx, q, user, next); err != nil {
			return err
		}
		if err = q.SetSessionReauth(ctx, db.SetSessionReauthParams{ReauthAt: proved, TokenHash: next.Hash}); err != nil {
			return err
		}
		if sent {
			if err = q.PutReauthCode(ctx, db.PutReauthCodeParams{TokenHash: next.Hash, CodeHash: code.CodeHash, Salt: code.Salt, Sent: code.Sent,
				FirstSentAt: code.FirstSentAt, LastSentAt: code.LastSentAt, ExpiresAt: now}); err != nil {
				return err
			}
		}
		if chat, err = endAgentsAndChat(ctx, q, user, now); err != nil {
			return err
		}
		return endEmailChanges(ctx, q, user, now)
	})
	if err == nil {
		s.tellUnlinked(ctx, chat)
	}
	return err
}

// RequestEmailChange sends a link to newEmail; the address changes only when
// it is clicked. It doesn't say whether another account has newEmail: whoever
// reads that inbox finds out when they click.
func (s *Store) RequestEmailChange(ctx context.Context, user string, session []byte, newEmail, site string, now time.Time) (PendingEmail, error) {
	newEmail = strings.TrimSpace(newEmail)
	if !ValidEmail(newEmail) {
		return PendingEmail{}, i18n.E("account.email_invalid")
	}
	var pending PendingEmail
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		if strings.EqualFold(account.Email, newEmail) {
			return ErrSameEmail
		}
		pending, err = s.sendEmailChange(ctx, q, account, newEmail, site, now)
		return err
	})
	return pending, err
}

// ResendEmailChange sends a new link for the address that is waiting, and the
// old link stops working.
func (s *Store) ResendEmailChange(ctx context.Context, user string, session []byte, site string, now time.Time) (PendingEmail, error) {
	var pending PendingEmail
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		waiting, err := q.PendingEmailChange(ctx, db.PendingEmailChangeParams{UserID: user, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoPendingEmail
		}
		if err != nil {
			return err
		}
		pending, err = s.sendEmailChange(ctx, q, account, waiting.Email, site, now)
		return err
	})
	return pending, err
}

// sendEmailChange makes a change link for newEmail, ending the older ones and
// their waiting emails, and queues email K. The caller holds the account's row.
// While email is off it is ErrMailOff, and the transaction leaves no link.
func (s *Store) sendEmailChange(ctx context.Context, q *db.Queries, account db.LockAccountRow, newEmail, site string, now time.Time) (PendingEmail, error) {
	asked, err := q.CountEmailChanges(ctx, db.CountEmailChangesParams{UserID: account.ID, Since: now.Add(-time.Hour)})
	if err != nil {
		return PendingEmail{}, err
	}
	if asked >= EmailChangesPerHour {
		return PendingEmail{}, ErrEmailChangeLimit
	}
	if err = endEmailChanges(ctx, q, account.ID, now); err != nil {
		return PendingEmail{}, err
	}
	token, hash, err := newResetToken()
	if err != nil {
		return PendingEmail{}, err
	}
	expires := now.Add(emailChangeLifetime)
	if err = q.CreateEmailToken(ctx, db.CreateEmailTokenParams{TokenHash: hash, UserID: account.ID, Purpose: purposeChange, Email: newEmail, CreatedAt: now, ExpiresAt: expires}); err != nil {
		return PendingEmail{}, err
	}
	lang := parseLang(account.Language)
	message := mail.EmailChange(lang, mail.TokenLink(site, lang, mail.ConfirmEmailPage, token))
	if err = s.queueEmail(ctx, q, account.ID, newEmail, mail.KindEmailChange, message, now, expires); err != nil {
		return PendingEmail{}, err
	}
	return PendingEmail{Email: newEmail, ExpiresAt: expires}, nil
}

// endEmailChanges ends an account's change links and their waiting emails.
func endEmailChanges(ctx context.Context, q *db.Queries, user string, now time.Time) error {
	if err := q.DeleteOldEmailTokens(ctx, now.Add(-24*time.Hour)); err != nil {
		return err
	}
	if err := q.EndEmailChanges(ctx, db.EndEmailChangesParams{UserID: user, Now: now}); err != nil {
		return err
	}
	return q.CancelUserEmails(ctx, db.CancelUserEmailsParams{UserID: &user, Now: &now, Kinds: []string{string(mail.KindEmailChange)}})
}

// CancelEmailChange takes back the address that is waiting.
func (s *Store) CancelEmailChange(ctx context.Context, user string, session []byte, now time.Time) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if _, err := lockSession(ctx, q, user, session, now); err != nil {
			return err
		}
		return endEmailChanges(ctx, q, user, now)
	})
}

// EmailChangeLink is what a change or undo link shows before it is used.
type EmailChangeLink struct {
	// From is the address the account has now; To is the one the link sets.
	From      string    `json:"from"`
	To        string    `json:"to"`
	CreatedAt time.Time `json:"created_at"`
}

// CheckEmailLink says what a change or undo link would do, without using it.
func (s *Store) CheckEmailLink(ctx context.Context, token string, undo bool, now time.Time) (EmailChangeLink, error) {
	purpose, invalid := linkPurpose(undo)
	link, err := s.Queries.EmailToken(ctx, db.EmailTokenParams{TokenHash: tokenHash(token), Purpose: purpose, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return EmailChangeLink{}, invalid
	}
	if err != nil {
		return EmailChangeLink{}, err
	}
	if link.DeletedAt != nil && !undo {
		return EmailChangeLink{}, invalid
	}
	return EmailChangeLink{From: link.AccountEmail, To: link.Email, CreatedAt: link.CreatedAt}, nil
}

// DeleteOldEmailTokens deletes the change and undo links used or expired
// before before. The outbox loop runs it.
func (s *Store) DeleteOldEmailTokens(ctx context.Context, before time.Time) error {
	return s.Queries.DeleteOldEmailTokens(ctx, before)
}

func linkPurpose(undo bool) (string, error) {
	if undo {
		return purposeUndo, ErrUndoLinkInvalid
	}
	return purposeChange, ErrEmailLinkInvalid
}

// claimEmailLink finds a working link and locks its account's row, then the
// link's own row: the same order as every other change to an account. A
// deleted account's undo links still work, so whoever took an account can't
// keep the address by deleting it; its change links don't.
func claimEmailLink(ctx context.Context, q *db.Queries, token string, undo bool, now time.Time) (db.LockAccountRow, db.ClaimEmailTokenRow, error) {
	purpose, invalid := linkPurpose(undo)
	hash := tokenHash(token)
	found, err := q.EmailToken(ctx, db.EmailTokenParams{TokenHash: hash, Purpose: purpose, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.LockAccountRow{}, db.ClaimEmailTokenRow{}, invalid
	}
	if err != nil {
		return db.LockAccountRow{}, db.ClaimEmailTokenRow{}, err
	}
	account, err := q.LockAccount(ctx, found.UserID)
	if err != nil {
		return db.LockAccountRow{}, db.ClaimEmailTokenRow{}, err
	}
	if account.DeletedAt != nil && !undo {
		return db.LockAccountRow{}, db.ClaimEmailTokenRow{}, invalid
	}
	link, err := q.ClaimEmailToken(ctx, db.ClaimEmailTokenParams{TokenHash: hash, Purpose: purpose, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.LockAccountRow{}, db.ClaimEmailTokenRow{}, invalid
	}
	return account, link, err
}

// setEmail changes an account's address. One another account took meanwhile,
// or that another account's undo link holds, is ErrEmailTaken.
func setEmail(ctx context.Context, q *db.Queries, user, email string, now time.Time) error {
	held, err := q.EmailHeld(ctx, db.EmailHeldParams{Email: email, UserID: user, Now: now})
	if err != nil {
		return err
	}
	if held {
		return ErrEmailTaken
	}
	err = q.SetUserEmail(ctx, db.SetUserEmailParams{ID: user, Email: email})
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == uniqueViolation {
		return ErrEmailTaken
	}
	return err
}

// ConfirmEmailChange uses a change link: the account takes the new address,
// its reset links (sent to the old one) go, and the old address gets email L
// with a link to change it back for 7 days. Sessions stay: the new address
// works, and the password was checked when the change was asked for. It
// returns the new address.
func (s *Store) ConfirmEmailChange(ctx context.Context, token, site string, now time.Time) (string, error) {
	var newEmail string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		account, link, err := claimEmailLink(ctx, q, token, false, now)
		if err != nil {
			return err
		}
		if err = setEmail(ctx, q, account.ID, link.Email, now); err != nil {
			return err
		}
		if err = q.UseEmailToken(ctx, db.UseEmailTokenParams{TokenHash: tokenHash(token), Now: &now}); err != nil {
			return err
		}
		if err = endEmailChanges(ctx, q, account.ID, now); err != nil {
			return err
		}
		if err = endResets(ctx, q, account.ID, now); err != nil {
			return err
		}
		undo, hash, err := newResetToken()
		if err != nil {
			return err
		}
		if err = q.CreateEmailToken(ctx, db.CreateEmailTokenParams{TokenHash: hash, UserID: account.ID, Purpose: purposeUndo, Email: account.Email, CreatedAt: now, ExpiresAt: now.Add(undoLifetime)}); err != nil {
			return err
		}
		lang := parseLang(account.Language)
		message := mail.EmailChanged(lang, link.Email, mail.TokenLink(site, lang, mail.UndoEmailPage, undo), now)
		newEmail = link.Email
		// It may wait as long as its link works: it is how the old address
		// learns of the change.
		return s.queueEmail(ctx, q, account.ID, account.Email, mail.KindEmailChanged, message, now, now.Add(undoLifetime))
	})
	return newEmail, err
}

// UndoEmailChange uses an undo link: the old address comes back, the
// password stops working, every session and change link of the account ends,
// and a normal account gets a fresh reset link. Whoever changed the address
// can't sign in with the password they knew, or ask for another change.
// Whoever opened the link proved they read the old inbox, which is all a reset
// email proves too. The undo links of later changes go; older ones keep
// working. A deleted account stays deleted: signing in after the reset offers
// to restore it. It returns the address and, for a normal account, the reset
// token.
func (s *Store) UndoEmailChange(ctx context.Context, token string, now time.Time) (email, reset string, err error) {
	locked, err := unusablePassword()
	if err != nil {
		return "", "", err
	}
	var chat UnlinkedChat
	err = s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		account, link, err := claimEmailLink(ctx, q, token, true, now)
		if err != nil {
			return err
		}
		if err = setEmail(ctx, q, account.ID, link.Email, now); err != nil {
			return err
		}
		if err = SetPassword(ctx, q, account.ID, locked); err != nil {
			return err
		}
		if err = q.DeleteUserSessions(ctx, &account.ID); err != nil {
			return err
		}
		if chat, err = endAgentsAndChat(ctx, q, account.ID, now); err != nil {
			return err
		}
		if err = q.DeleteNewerUndoLinks(ctx, db.DeleteNewerUndoLinksParams{UserID: account.ID, Since: link.CreatedAt}); err != nil {
			return err
		}
		if err = endEmailChanges(ctx, q, account.ID, now); err != nil {
			return err
		}
		if err = endResets(ctx, q, account.ID, now); err != nil {
			return err
		}
		email = link.Email
		if account.Role == RoleAdmin || account.BlockedAt != nil {
			// The form doesn't reset an admin's password: reset-password does.
			// A blocked account can't sign in, so it gets none either.
			return nil
		}
		reset, err = createReset(ctx, q, account.ID, false, now)
		return err
	})
	if err != nil {
		return "", "", err
	}
	s.tellUnlinked(ctx, chat)
	return email, reset, nil
}

// unusablePassword is a hash no password matches: random bytes where the
// PBKDF2 key would be. Only a reset opens the account again.
func unusablePassword() (PasswordHash, error) {
	salt, hash := make([]byte, 16), make([]byte, 32)
	if _, err := rand.Read(salt); err != nil {
		return PasswordHash{}, err
	}
	if _, err := rand.Read(hash); err != nil {
		return PasswordHash{}, err
	}
	return PasswordHash{salt: salt, hash: hash}, nil
}

// DeleteAccount deletes an account softly: it can't sign in at once, its
// products are archived and stop, its open price checks fail, every session,
// reset link, change link and Telegram code ends, and email M goes out. Its
// data stays, so signing in can restore it. Its undo links keep working, so
// someone who changed the address and then deleted the account can't keep the
// owner out. An admin is refused: remove-admin comes first. session is this
// request's. It returns the account's address. An admin deletes another
// account the same way with AdminAction.
//
// TODO(#14, Legal & privacy): anonymise accounts deleted more than
// RestoreWindow ago (wipe the email and password hash, or delete the row with
// its watches). Until then a deleted account is kept; signing in restores it
// within RestoreWindow (#113).
func (s *Store) DeleteAccount(ctx context.Context, user string, session []byte, site string, now time.Time) (string, error) {
	var email string
	err := s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		account, err := lockSession(ctx, q, user, session, now)
		if err != nil {
			return err
		}
		if account.Role == RoleAdmin {
			return ErrAdminOnServer
		}
		email = account.Email
		return s.deleteAccount(ctx, q, account, false, site, now)
	})
	return email, err
}

// deleteAccount does DeleteAccount's work, for an account the caller has
// locked, with the watches, and allowed to go. byAdmin: an admin deleted it
// on the Gebruikers page, which its email says instead of "you deleted".
func (s *Store) deleteAccount(ctx context.Context, q *db.Queries, account db.LockAccountRow, byAdmin bool, site string, now time.Time) error {
	user := account.ID
	deletedAt, err := q.MarkUserDeleted(ctx, user)
	if err != nil {
		return err
	}
	watches, err := q.ArchiveUserWatches(ctx, &user)
	if err != nil {
		return err
	}
	if err = q.BuyRulesOffForUser(ctx, &user); err != nil {
		return err
	}
	for _, watch := range watches {
		if err = q.CancelPendingAlerts(ctx, db.CancelPendingAlertsParams{WatchID: watch, FinishedAt: &now}); err != nil {
			return err
		}
	}
	if err = q.CancelUserDrafts(ctx, db.CancelUserDraftsParams{UserID: &user, Reason: "Account deleted"}); err != nil {
		return err
	}
	if err = stopNegotiations(ctx, q, user, ReasonAccountDeleted, now); err != nil {
		return err
	}
	// A deleted account keeps no Marktplaats session; signing in to restore it
	// doesn't bring one back.
	if err = deleteSession(ctx, q, user); err != nil {
		return err
	}
	if err = q.FailUserPriceChecks(ctx, db.FailUserPriceChecksParams{UserID: &user, Error: NoteOf(i18n.E("account.price_check_deleted"))}); err != nil {
		return err
	}
	if err = endAccess(ctx, q, user, now); err != nil {
		return err
	}
	lang := parseLang(account.Language)
	message := mail.AccountDeleted(lang, site, deletedAt)
	if byAdmin {
		message = mail.AccountDeletedByAdmin(lang, site, deletedAt, account.BlockedAt == nil)
	}
	return s.queueEmail(ctx, q, user, account.Email, mail.KindAccountDeleted, message, now, now.Add(accountEmailLifetime))
}

// endAccess ends every way into an account: its sessions, change links,
// reset links, AI keys, apps and Telegram link (#107). A delete and a block
// do this; the chat isn't told, and a restore or unblock doesn't link it
// again. The caller runs in WithWatchesLocked and holds the account's row.
func endAccess(ctx context.Context, q *db.Queries, user string, now time.Time) error {
	if err := q.DeleteUserSessions(ctx, &user); err != nil {
		return err
	}
	if _, err := endAgentsAndChat(ctx, q, user, now); err != nil {
		return err
	}
	if err := endEmailChanges(ctx, q, user, now); err != nil {
		return err
	}
	return endResets(ctx, q, user, now)
}

// DeletedAccount is a deleted account a restore holds.
type DeletedAccount struct {
	Account   Account
	DeletedAt time.Time
}

// RestoreWindow is how long a deleted account can be restored by signing in
// (#113): the month before #14 anonymises it. Someone who had the password,
// and was why the owner deleted the account, can't bring it back later.
const RestoreWindow = 30 * 24 * time.Hour

// Restorable says whether an account deleted at deletedAt can still be
// restored at now.
func Restorable(deletedAt, now time.Time) bool { return now.Before(deletedAt.Add(RestoreWindow)) }

// LockDeletedAccount locks a deleted account's row for a restore, in the
// transaction of q (which holds the limits' lock). It returns
// ErrAccountDeleted's opposite, ErrNoAccount, when the account isn't deleted,
// and ErrRestoreExpired when it was deleted RestoreWindow or longer ago.
func LockDeletedAccount(ctx context.Context, q *db.Queries, user string, now time.Time) (DeletedAccount, error) {
	account, err := q.LockAccount(ctx, user)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && account.DeletedAt == nil {
		return DeletedAccount{}, ErrNoAccount
	}
	if err != nil {
		return DeletedAccount{}, err
	}
	if !Restorable(*account.DeletedAt, now) {
		return DeletedAccount{}, ErrRestoreExpired
	}
	return DeletedAccount{Account: Account{ID: account.ID, Email: account.Email, Role: account.Role, Language: parseLang(account.Language)}, DeletedAt: *account.DeletedAt}, nil
}

// FinishRestore makes a deleted account active again and queues "Je account
// is hersteld", unless email is off. The caller brought its products back
// first, in the transaction of q.
func (s *Store) FinishRestore(ctx context.Context, q *db.Queries, account Account, site string, now time.Time) error {
	if err := q.ClearUserDeleted(ctx, account.ID); err != nil {
		return err
	}
	return s.queueEmail(ctx, q, account.ID, account.Email, mail.KindAccountRestored, mail.AccountRestored(account.Language, site), now, now.Add(accountEmailLifetime))
}
