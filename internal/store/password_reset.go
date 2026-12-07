package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// Password reset (#16). The form on /wachtwoord-vergeten emails a one-time
// link to a normal account that isn't blocked, and so does the admin page;
// reset-password on the server makes one for any account, admins included.
// A link works for an hour, once, and only the newest one of an account works.
// Choosing the new password ends every session of the account and sends the
// "password changed" email.
const (
	// ResetLinkLifetime is how long a link works. Its email expires with it.
	ResetLinkLifetime = time.Hour
	// ResetEmailsPerHour is how many reset emails one account gets in an hour,
	// from the form and the admin page together. More requests on the form get
	// the same answer, and nothing is sent.
	ResetEmailsPerHour = 3
	// changedEmailLifetime is how long the "password changed" email may wait
	// in the outbox for the provider.
	changedEmailLifetime = 24 * time.Hour
)

// ErrResetLinkInvalid is a link that is expired, used or replaced, or one from
// the form for an account that has become an admin since.
var ErrResetLinkInvalid = i18n.E("account.reset_link_invalid")

// ResetOutcome is what a request on the form did, for the log only: the
// answer is the same for each.
type ResetOutcome string

const (
	ResetSent    ResetOutcome = "sent"
	ResetUnknown ResetOutcome = "unknown_email"
	ResetAdmin   ResetOutcome = "admin_refused"
	ResetLimited ResetOutcome = "account_limit"
	ResetBlocked ResetOutcome = "blocked_refused"
)

// PasswordHash is a new password, checked against the rule and hashed, ready
// for SetPassword. Hashing takes a moment (PBKDF2), so it happens before a
// transaction starts, not inside one.
type PasswordHash struct {
	salt, hash []byte
}

// PasswordRule is the rule for every new password, at sign-up and after: 10
// to 200 characters.
func PasswordRule(password string) error {
	if len(password) < minAccountPassword || len(password) > 200 {
		return i18n.E("account.password_short")
	}
	return nil
}

// HashNewPassword checks password against PasswordRule and hashes it with a
// new salt.
func HashNewPassword(password string) (PasswordHash, error) {
	if err := PasswordRule(password); err != nil {
		return PasswordHash{}, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return PasswordHash{}, err
	}
	return PasswordHash{salt: salt, hash: hashPassword(password, salt)}, nil
}

// SetPassword stores a new password for account user. The reset uses it, and
// the account page's change password will (#17).
func SetPassword(ctx context.Context, q *db.Queries, user string, p PasswordHash) error {
	if p.hash == nil {
		return errors.New("password not hashed")
	}
	n, err := q.SetUserPassword(ctx, db.SetUserPasswordParams{ID: user, Salt: p.salt, PasswordHash: p.hash})
	if err == nil && n == 0 {
		err = ErrNoAccount
	}
	return err
}

// newResetToken returns a link's token: 32 random bytes as hex, and its hash,
// which is all the database keeps.
func newResetToken() (token string, hash []byte, err error) {
	random := make([]byte, 32)
	if _, err = rand.Read(random); err != nil {
		return "", nil, err
	}
	token = hex.EncodeToString(random)
	return token, tokenHash(token), nil
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// RequestReset is the form: for a normal account with this email, it makes a
// link and queues its email, unless the account got ResetEmailsPerHour in the
// last hour. It returns the account's ID ("" for an unknown email) and what it
// did, which the caller only logs. site is APP_URL, which the link starts with.
func (s *Store) RequestReset(ctx context.Context, email, site string, now time.Time) (string, ResetOutcome, error) {
	var user string
	outcome := ResetSent
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		var err error
		user, outcome, err = s.requestReset(ctx, q, email, site, now)
		if err != nil || outcome == ResetSent {
			return err
		}
		// No email, but a slot as for one: the budget can't tell addresses
		// apart. The form is open to anyone, so its links are public (#106):
		// made-up addresses can't reach the accounts' quarter.
		return s.countMailBudget(ctx, q, MailPublic, now)
	})
	if err != nil {
		return "", "", err
	}
	return user, outcome, nil
}

// requestReset is RequestReset in its transaction.
func (s *Store) requestReset(ctx context.Context, q *db.Queries, email, site string, now time.Time) (string, ResetOutcome, error) {
	account, err := q.LockUserByEmail(ctx, strings.TrimSpace(email))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ResetUnknown, nil
	}
	if err != nil {
		return "", "", err
	}
	switch {
	case account.Role == RoleAdmin:
		return account.ID, ResetAdmin, nil
	case account.BlockedAt != nil:
		return account.ID, ResetBlocked, nil
	}
	limited, err := resetLimited(ctx, q, account.ID, now)
	if err != nil {
		return "", "", err
	}
	if limited {
		return account.ID, ResetLimited, nil
	}
	return account.ID, ResetSent, s.sendReset(ctx, q, MailPublic, account.ID, account.Email, parseLang(account.Language), site, now)
}

// resetLimited reports whether the account got ResetEmailsPerHour reset
// emails in the last hour: from the form, or sent by an admin.
func resetLimited(ctx context.Context, q *db.Queries, user string, now time.Time) (bool, error) {
	sent, err := q.CountResetEmails(ctx, db.CountResetEmailsParams{UserID: &user, Since: now.Add(-time.Hour)})
	return sent >= ResetEmailsPerHour, err
}

// sendReset makes a link for a normal account and queues the reset email the
// form sends, in the account's language. The caller holds the account's row.
// While email is off it is ErrMailOff, and the transaction leaves no link.
func (s *Store) sendReset(ctx context.Context, q *db.Queries, group MailGroup, user, email string, lang i18n.Lang, site string, now time.Time) error {
	token, err := createReset(ctx, q, user, false, now)
	if err != nil {
		return err
	}
	message := mail.PasswordReset(lang, email, mail.ResetLink(site, lang, token))
	return s.queueEmailAs(ctx, q, group, user, email, mail.KindPasswordReset, message, now, now.Add(ResetLinkLifetime))
}

// createReset makes a link for an account, ending its older ones and the
// reset emails still waiting for them, and returns the token. The caller holds
// the account's users row (LockUserByEmail): every transaction that changes an
// account's links locks that row first, so they can't deadlock.
func createReset(ctx context.Context, q *db.Queries, user string, byServer bool, now time.Time) (string, error) {
	// Used and expired links of every account go a day later; the outbox loop
	// does this too. In a transaction a failed statement ends it, so this error
	// isn't ignored.
	if err := q.DeleteOldPasswordResets(ctx, now.Add(-24*time.Hour)); err != nil {
		return "", err
	}
	if err := q.DeleteUserPasswordResets(ctx, user); err != nil {
		return "", err
	}
	if err := q.CancelResetEmails(ctx, db.CancelResetEmailsParams{UserID: &user, Now: &now}); err != nil {
		return "", err
	}
	token, hash, err := newResetToken()
	if err != nil {
		return "", err
	}
	err = q.CreatePasswordReset(ctx, db.CreatePasswordResetParams{TokenHash: hash, UserID: user, CreatedAt: now, ExpiresAt: now.Add(ResetLinkLifetime), ByServer: byServer})
	return token, err
}

// ErrReopenBlocked: reset-password -restore for a blocked account, which
// signing in couldn't restore anyway. Unblock it first.
var ErrReopenBlocked = errors.New("the account is blocked: unblock it before -restore")

// ServerReset is reset-password on the server: a link for any account, admins
// included, which nobody emails; the command prints it. It ends the account's
// older links, like the form does. reopen (-restore, #113) also lets a deleted
// account be restored for RestoreWindow from now, and makes its old password
// stop working at once, so only the link lets anyone in; reopened says it was
// deleted. It refuses a blocked account (ErrReopenBlocked).
func ServerReset(ctx context.Context, pool *pgxpool.Pool, email string, reopen bool, now time.Time) (token string, account Account, reopened bool, err error) {
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		user, err := q.LockUserByEmail(ctx, strings.TrimSpace(email))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAccount
		}
		if err != nil {
			return err
		}
		account = Account{ID: user.ID, Email: user.Email, Role: user.Role, Language: parseLang(user.Language)}
		if reopen {
			if user.BlockedAt != nil {
				return ErrReopenBlocked
			}
			scrambled := make([]byte, 32)
			if _, err := rand.Read(scrambled); err != nil {
				return err
			}
			n, err := q.ReopenRestore(ctx, db.ReopenRestoreParams{Now: now, PasswordHash: scrambled, UserID: user.ID})
			if err != nil {
				return err
			}
			reopened = n > 0
		}
		token, err = createReset(ctx, q, user.ID, true, now)
		return err
	})
	if err != nil {
		return "", Account{}, false, err
	}
	return token, account, reopened, nil
}

// DeleteOldPasswordResets deletes the links used or expired before before.
func (s *Store) DeleteOldPasswordResets(ctx context.Context, before time.Time) error {
	return s.Queries.DeleteOldPasswordResets(ctx, before)
}

// formLinkRefused reports whether a link doesn't work for its account as it
// is now: one the form or the admin page sent, for an account that has become
// an admin or was blocked since. A block ends the links too; this holds
// whatever got past that. A link from reset-password works for every account.
func formLinkRefused(byServer bool, role string, blockedAt *time.Time) bool {
	return !byServer && (role == RoleAdmin || blockedAt != nil)
}

// CheckReset returns the email of the account a link is for, without using
// the link. A link from the form doesn't work for an admin or a blocked
// account.
func (s *Store) CheckReset(ctx context.Context, token string, now time.Time) (string, error) {
	reset, err := s.Queries.PasswordReset(ctx, db.PasswordResetParams{TokenHash: tokenHash(token), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrResetLinkInvalid
	}
	if err != nil {
		return "", err
	}
	if formLinkRefused(reset.ByServer, reset.Role, reset.BlockedAt) {
		return "", ErrResetLinkInvalid
	}
	return reset.Email, nil
}

// ConfirmReset uses a link: in one transaction it stores the new password,
// marks the link used and ends the account's other links and their waiting
// emails, signs the account out everywhere and queues the "password changed"
// email, unless email is off. It returns the account's ID and email.
func (s *Store) ConfirmReset(ctx context.Context, token string, password PasswordHash, site string, now time.Time) (user, email string, err error) {
	var chat UnlinkedChat
	err = s.WithWatchesLocked(ctx, func(q *db.Queries) error {
		hash := tokenHash(token)
		// The link's account first, then the account's row, then the link:
		// the same order as the form and make-admin, so they can't deadlock.
		found, err := q.PasswordReset(ctx, db.PasswordResetParams{TokenHash: hash, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetLinkInvalid
		}
		if err != nil {
			return err
		}
		account, err := q.LockUser(ctx, found.UserID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetLinkInvalid
		}
		if err != nil {
			return err
		}
		// Again, holding the link: it is used once, even when two saves come at
		// the same moment.
		reset, err := q.ClaimPasswordReset(ctx, db.ClaimPasswordResetParams{TokenHash: hash, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrResetLinkInvalid
		}
		if err != nil {
			return err
		}
		// The role as it is now, under the account's lock: a form link of an
		// account made admin, or blocked, since doesn't work.
		admin := account.Role == RoleAdmin
		if formLinkRefused(reset.ByServer, account.Role, account.BlockedAt) {
			return ErrResetLinkInvalid
		}
		if err = SetPassword(ctx, q, account.ID, password); err != nil {
			return err
		}
		if err = q.UsePasswordReset(ctx, db.UsePasswordResetParams{TokenHash: hash, Now: &now}); err != nil {
			return err
		}
		if err = q.DeleteOtherPasswordResets(ctx, db.DeleteOtherPasswordResetsParams{UserID: account.ID, TokenHash: hash}); err != nil {
			return err
		}
		if err = q.CancelResetEmails(ctx, db.CancelResetEmailsParams{UserID: &account.ID, Now: &now}); err != nil {
			return err
		}
		if err = q.DeleteUserSessions(ctx, &account.ID); err != nil {
			return err
		}
		// Whoever knew the old password may have made a key for an AI agent,
		// let an app in or linked their own Telegram (#107).
		if chat, err = endAgentsAndChat(ctx, q, account.ID, now); err != nil {
			return err
		}
		// An address waiting for its link goes too (#17): whoever asked for it
		// may have known the old password.
		if err = endEmailChanges(ctx, q, account.ID, now); err != nil {
			return err
		}
		lang := parseLang(account.Language)
		message := mail.PasswordChanged(lang, account.Email, site, now, admin, false)
		user, email = account.ID, account.Email
		return s.queueEmail(ctx, q, account.ID, account.Email, mail.KindPasswordChanged, message, now, now.Add(changedEmailLifetime))
	})
	if err != nil {
		return "", "", err
	}
	s.tellUnlinked(ctx, chat)
	return user, email, nil
}
