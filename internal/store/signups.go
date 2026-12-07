package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// Verify the email address at sign-up (#18). Account maken makes a pending
// sign-up, not an account: the email has a 6-digit code to type in the tab
// that signed up, and a link that does the same. Only then is the users row
// made, so every account has an address its owner confirmed.
//
// An address that already has an account gets exactly the same answers, from
// a row whose code and link were never sent, and its owner gets "Je hebt al
// een account" at most once a day. So sign-up doesn't tell who has an account.
const (
	// SignupLifetime is how long a code and its link work, from the last send.
	SignupLifetime = time.Hour
	// SignupResendGap is the time between two codes for one address.
	SignupResendGap = time.Minute
	// SignupCodesPerHour is how many codes one address gets in an hour from
	// one network, signing up again included, and SignupCodesPerAddressHour
	// from all networks together (#109).
	SignupCodesPerHour        = 3
	SignupCodesPerAddressHour = 6
	// SignupTries is how many wrong codes stop a code.
	SignupTries = 5
	// existsEmailEvery is how often "Je hebt al een account" may go to one
	// account.
	existsEmailEvery = 24 * time.Hour
)

var (
	ErrSignupUsedUp        = i18n.E("signup.code_used_up")
	ErrSignupCodeLocked    = i18n.E("signup.code_locked") // ErrCodeLocked in sign-up's words (#109)
	ErrSignupExpired       = i18n.E("signup.code_expired")
	ErrSignupDone          = i18n.E("signup.done")
	ErrSignupGone          = i18n.E("signup.gone")
	ErrSignupLinkInvalid   = i18n.E("signup.link_invalid")
	ErrSignupWrongPassword = i18n.E("signup.wrong_password")
	ErrSignupEmailLimit    = i18n.E("signup.email_limit")
)

// ErrSignupCodeWrong is a wrong code; TriesLeft is how many more may be typed.
type ErrSignupCodeWrong struct{ TriesLeft int }

func (e ErrSignupCodeWrong) Error() string { return e.I18n().Error() }

// I18n is the error in the app's words.
func (e ErrSignupCodeWrong) I18n() *i18n.Error {
	if e.TriesLeft == 1 {
		return i18n.E("signup.code_wrong_one")
	}
	return i18n.E("signup.code_wrong", e.TriesLeft)
}

// ErrSignupResendWait is a resend within SignupResendGap of the last code.
type ErrSignupResendWait struct{ Seconds int }

func (e ErrSignupResendWait) Error() string { return e.I18n().Error() }

// I18n is the error in the app's words.
func (e ErrSignupResendWait) I18n() *i18n.Error { return i18n.E("signup.resend_wait", e.Seconds) }

// SignupStart is what Account maken sends, with the password already checked
// against the rule and hashed (HashNewPassword), outside any transaction.
type SignupStart struct {
	Email    string
	Password PasswordHash
	Lang     i18n.Lang
	// The product typed on the landing page, and the answer to "Wil je MCP
	// gebruiken?": a link opened in another browser carries on with them.
	Prompt string
	MCP    bool
	// Network is the asking client's network, for the code limits (#109).
	Network string
}

// Confirmed is a sign-up whose code or link was right: the account now
// exists, and next is its session.
type Confirmed struct {
	User, Email, Prompt string
	MCP                 bool
}

// newSignupSecrets makes the secrets of one send: a code of six digits, drawn
// uniformly, and a link token. The code's MAC (codes.go) is salted with the
// link's hash, which is random and the row's own.
func (s *Store) newSignupSecrets() (code, link string, codeHash, linkHash []byte, err error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", "", nil, nil, err
	}
	code = fmt.Sprintf("%06d", n.Int64())
	link, linkHash, err = newResetToken()
	if err != nil {
		return "", "", nil, nil, err
	}
	if codeHash, err = s.codeHash(linkHash, code); err != nil {
		return "", "", nil, nil, err
	}
	return code, link, codeHash, linkHash, nil
}

// randomBytes is n random bytes, for the password of a row that can never be
// confirmed.
func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return b, err
}

// StartSignup makes the pending sign-up for in.Email, replacing one that was
// there, and queues its email: the code for a new address, "Je hebt al een
// account" for a taken one. It returns the ticket for the mp_signup cookie,
// which ties this browser to the sign-up. site is APP_URL; without it the
// email has the code only. While email is off it is ErrMailOff, for a taken
// address as for a free one: SignupWithoutEmail makes the account instead.
func (s *Store) StartSignup(ctx context.Context, in SignupStart, site string, now time.Time) (ticket string, err error) {
	// Before anything: a taken address that got "Je hebt al een account"
	// today queues no email, so queueEmail wouldn't refuse it.
	if s.MailOff {
		return "", ErrMailOff
	}
	email := strings.TrimSpace(in.Email)
	ticket, ticketHash, err := newResetToken()
	if err != nil {
		return "", err
	}
	code, link, codeHash, linkHash, err := s.newSignupSecrets()
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		// Done and expired sign-ups go a day later. A failed statement ends a
		// transaction, so the error isn't ignored.
		if err := q.DeleteOldPendingSignups(ctx, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		// The address, then the account, then the pending sign-up: the order
		// StartCodeSignIn uses, so two starts at once take turns.
		if err := q.LockEmailAddress(ctx, email); err != nil {
			return err
		}
		account, err := q.LockAccountForSignup(ctx, email)
		existing := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := s.codeSendAllowed(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		known, err := s.isKnown(ctx, q, email, in.Network, now)
		if err != nil {
			return err
		}
		sent, first := int32(1), now
		old, err := q.LockPendingSignupByEmail(ctx, email)
		switch {
		case err == nil:
			// An open code sign-in stays: a stranger's sign-up mustn't stop
			// its codes (#109).
			if old.ByCode && codeOpen(old, now) == nil {
				return ErrCodePending
			}
			// Signing up again replaces the sign-up, but its codes still count.
			if old.FirstSentAt.After(now.Add(-time.Hour)) {
				if old.CodesSent >= SignupCodesPerAddressHour && !known {
					return ErrSignupEmailLimit
				}
				sent, first = old.CodesSent+1, old.FirstSentAt
			}
			if err := q.DeletePendingSignup(ctx, old.ID); err != nil {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		salt, hash := in.Password.salt, in.Password.hash
		if existing {
			// The hash was made anyway, so this takes as long; it is never
			// stored for an address that has an account.
			if salt, err = randomBytes(16); err != nil {
				return err
			}
			if hash, err = randomBytes(32); err != nil {
				return err
			}
		}
		id, err := q.CreatePendingSignup(ctx, db.CreatePendingSignupParams{
			Email: email, Existing: existing, TicketHash: ticketHash, Salt: salt, PasswordHash: hash,
			CodeHash: codeHash, LinkHash: linkHash, Language: string(in.Lang), Prompt: in.Prompt, Mcp: in.MCP,
			CodesSent: sent, FirstSentAt: first, LastSentAt: now, CreatedAt: now, ExpiresAt: now.Add(SignupLifetime),
		})
		if err != nil {
			return err
		}
		if err := countCodeSent(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		if existing {
			return s.queueExistsEmail(ctx, q, account, email, site, now)
		}
		return s.queueCodeEmail(ctx, q, id, email, in.Lang, code, link, site, now)
	})
	if err != nil {
		return "", err
	}
	return ticket, nil
}

// queueCodeEmail queues email E. It expires with its code.
func (s *Store) queueCodeEmail(ctx context.Context, q *db.Queries, signup, email string, lang i18n.Lang, code, link, site string, now time.Time) error {
	url := ""
	if site != "" {
		url = mail.TokenLink(site, lang, mail.ConfirmAccountPage, link)
	}
	return s.queueSignupEmail(ctx, q, signup, email, mail.KindSignupCode, mail.SignupCode(lang, code, url), now, now.Add(SignupLifetime))
}

// queueExistsEmail queues email F for the owner of a taken address, unless it
// got one in the last day.
func (s *Store) queueExistsEmail(ctx context.Context, q *db.Queries, account db.LockAccountForSignupRow, email, site string, now time.Time) error {
	n, err := q.CountAccountExistsEmails(ctx, db.CountAccountExistsEmailsParams{UserID: &account.ID, Since: now.Add(-existsEmailEvery)})
	if err != nil {
		return err
	}
	if n > 0 {
		// No email, but a slot as for a code: the budget can't tell them apart.
		return s.countMailBudget(ctx, q, MailPublic, now)
	}
	message := mail.AccountExists(parseLang(account.Language), site, now, account.Role == RoleAdmin, account.DeletedAt != nil)
	return s.queueEmail(ctx, q, account.ID, email, mail.KindAccountExists, message, now, now.Add(existsEmailEvery))
}

// errMailOn refuses SignupWithoutEmail while email works: then only the code
// or the link makes an account.
var errMailOn = errors.New("sign-up without a code only while email is off")

// SignupWithoutEmail makes the account of in at once, signed in with next, for
// Account maken while email is switched off (MAIL_ENABLED=false): no code can
// reach the inbox, so the address is not confirmed. It counts as the
// account's first sign-in, like a confirmed sign-up, and a sign-up of the same
// address still waiting for its code goes, with its emails. An address with an
// account, blocked or deleted ones included, or held by another account's undo
// link, is ErrAccountExists, as when a code comes back for it.
func (s *Store) SignupWithoutEmail(ctx context.Context, in SignupStart, next NewSession, now time.Time) (Confirmed, error) {
	if !s.MailOff {
		return Confirmed{}, errMailOn
	}
	if in.Password.hash == nil {
		return Confirmed{}, errors.New("password not hashed")
	}
	email := strings.TrimSpace(in.Email)
	var done Confirmed
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeleteOldPendingSignups(ctx, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		// The account first, then the pending sign-up: the order StartSignup
		// uses.
		_, err := q.LockAccountForSignup(ctx, email)
		if err == nil {
			return ErrAccountExists
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		old, err := q.LockPendingSignupByEmail(ctx, email)
		switch {
		case err == nil:
			if err := q.DeletePendingSignup(ctx, old.ID); err != nil {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		user, err := q.CreateUser(ctx, db.CreateUserParams{Email: email, Salt: in.Password.salt, PasswordHash: in.Password.hash, Language: string(in.Lang)})
		if errors.Is(err, pgx.ErrNoRows) {
			// Taken a moment ago, or held by an undo link.
			return ErrAccountExists
		}
		if err != nil {
			return err
		}
		if err := q.CreateSession(ctx, db.CreateSessionParams{TokenHash: next.Hash, UserID: &user, CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt}); err != nil {
			return err
		}
		if err := q.SetLastSignIn(ctx, db.SetLastSignInParams{ID: user, Now: &next.CreatedAt}); err != nil {
			return err
		}
		done = Confirmed{User: user, Email: email, Prompt: in.Prompt, MCP: in.MCP}
		return nil
	})
	if err != nil {
		return Confirmed{}, err
	}
	return done, nil
}

// stillOpen says why a sign-up's code can't be used any more, or nil.
func stillOpen(row db.PendingSignup, now time.Time) error {
	switch {
	case row.DoneAt != nil:
		return ErrSignupDone
	case !row.ExpiresAt.After(now):
		return ErrSignupExpired
	case row.WrongTries >= SignupTries:
		return ErrSignupUsedUp
	}
	return nil
}

// VerifySignupCode checks the code typed in the tab with ticket. The right
// one makes the account and its session next, in one transaction. A wrong one
// returns ErrSignupCodeWrong, and the last wrong one ErrSignupUsedUp. Wrong
// codes count as a code sign-in's do, from network (#109), and close it the
// same way: ErrCodeLocked.
func (s *Store) VerifySignupCode(ctx context.Context, ticket, code, network string, next NewSession, now time.Time) (Confirmed, error) {
	var done Confirmed
	var wrong error
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		row, err := q.LockPendingSignupByTicket(ctx, tokenHash(ticket))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		if err := stillOpen(row, now); err != nil {
			return err
		}
		if err := lockNetwork(ctx, q, network); err != nil {
			return err
		}
		if locked, err := signupLocked(ctx, q, row.Email, network, now); err != nil || locked {
			if err == nil {
				err = ErrCodeLocked
			}
			return err
		}
		right, err := s.codeMatches(row.LinkHash, strings.TrimSpace(code), row.CodeHash)
		if err != nil {
			return err
		}
		if !right || row.Existing {
			tries, err := q.WrongSignupCode(ctx, row.ID)
			if err != nil {
				return err
			}
			if err := countWrongCode(ctx, q, row.Email, network, 1, now); err != nil {
				return err
			}
			// Kept: the try counts. The error goes out after the commit.
			if left := SignupTries - int(tries); left > 0 {
				wrong = ErrSignupCodeWrong{TriesLeft: left}
			} else {
				wrong = ErrSignupUsedUp
			}
			return nil
		}
		done, err = completeSignup(ctx, q, row, next, now)
		return err
	})
	if err != nil {
		return Confirmed{}, err
	}
	if wrong != nil {
		return Confirmed{}, wrong
	}
	return done, nil
}

// completeSignup makes the account of a confirmed sign-up and its session.
// An address taken since (by #17's email change) is ErrAccountExists: the
// code or link proved the inbox, so saying so is safe.
func completeSignup(ctx context.Context, q *db.Queries, row db.PendingSignup, next NewSession, now time.Time) (Confirmed, error) {
	user, err := q.CreateUser(ctx, db.CreateUserParams{Email: row.Email, Salt: row.Salt, PasswordHash: row.PasswordHash, Language: row.Language})
	if errors.Is(err, pgx.ErrNoRows) {
		return Confirmed{}, ErrAccountExists
	}
	if err != nil {
		return Confirmed{}, err
	}
	if err := q.SignupDone(ctx, db.SignupDoneParams{ID: row.ID, Now: &now}); err != nil {
		return Confirmed{}, err
	}
	if err := q.CancelSignupEmails(ctx, db.CancelSignupEmailsParams{SignupID: &row.ID, Now: &now}); err != nil {
		return Confirmed{}, err
	}
	if err := q.CreateSession(ctx, db.CreateSessionParams{TokenHash: next.Hash, UserID: &user, CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt}); err != nil {
		return Confirmed{}, err
	}
	// The first sign-in, for the admin page.
	if err := q.SetLastSignIn(ctx, db.SetLastSignInParams{ID: user, Now: &next.CreatedAt}); err != nil {
		return Confirmed{}, err
	}
	return Confirmed{User: user, Email: row.Email, Prompt: row.Prompt, MCP: row.Mcp}, nil
}

// ResendSignup makes a new code and link for the sign-up with ticket, so the
// old ones stop, and queues the email again: E for a new address, F (at most
// once a day) for a taken one. The limits are the same for both. While email
// is off it is ErrMailOff, and the sign-up stays as it was.
func (s *Store) ResendSignup(ctx context.Context, ticket, site, network string, now time.Time) error {
	if s.MailOff {
		return ErrMailOff
	}
	hash := tokenHash(ticket)
	// Its address first, without a lock: the account is locked before the
	// sign-up, as StartSignup does.
	peek, err := s.Queries.PendingSignupByTicket(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSignupGone
	}
	if err != nil {
		return err
	}
	code, link, codeHash, linkHash, err := s.newSignupSecrets()
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.LockEmailAddress(ctx, peek.Email); err != nil {
			return err
		}
		account, err := q.LockAccountForSignup(ctx, peek.Email)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		row, err := q.LockPendingSignupByTicket(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		if row.DoneAt != nil {
			return ErrSignupDone
		}
		if wait := row.LastSentAt.Add(SignupResendGap).Sub(now); wait > 0 {
			return ErrSignupResendWait{Seconds: int(wait.Seconds()) + 1}
		}
		known, err := s.isKnown(ctx, q, row.Email, network, now)
		if err != nil {
			return err
		}
		sent, first := int32(1), now
		if row.FirstSentAt.After(now.Add(-time.Hour)) {
			if row.CodesSent >= SignupCodesPerAddressHour && !known {
				return ErrSignupEmailLimit
			}
			sent, first = row.CodesSent+1, row.FirstSentAt
		}
		if err := s.codeSendAllowed(ctx, q, row.Email, network, now); err != nil {
			return err
		}
		if err := q.NewSignupCode(ctx, db.NewSignupCodeParams{ID: row.ID, CodeHash: codeHash, LinkHash: linkHash, CodesSent: sent, FirstSentAt: first, LastSentAt: now, ExpiresAt: now.Add(SignupLifetime)}); err != nil {
			return err
		}
		if err := countCodeSent(ctx, q, row.Email, network, now); err != nil {
			return err
		}
		if err := q.CancelSignupEmails(ctx, db.CancelSignupEmailsParams{SignupID: &row.ID, Now: &now}); err != nil {
			return err
		}
		if row.Existing {
			if account.ID == "" {
				// The account went meanwhile; nothing to tell anyone, but a
				// slot as for an email, so the budget can't tell.
				return s.countMailBudget(ctx, q, MailPublic, now)
			}
			return s.queueExistsEmail(ctx, q, account, row.Email, site, now)
		}
		return s.queueCodeEmail(ctx, q, row.ID, row.Email, parseLang(row.Language), code, link, site, now)
	})
}

// DeleteOldPendingSignups deletes the sign-ups done or expired before before.
func (s *Store) DeleteOldPendingSignups(ctx context.Context, before time.Time) error {
	return s.Queries.DeleteOldPendingSignups(ctx, before)
}

// CheckSignupLink says whom a link is for, and whether this browser (ticket,
// "" without the cookie) is the one that signed up, without using the link.
func (s *Store) CheckSignupLink(ctx context.Context, link, ticket string, now time.Time) (email string, sameBrowser bool, err error) {
	row, err := s.Queries.PendingSignupByLink(ctx, db.PendingSignupByLinkParams{LinkHash: tokenHash(link), Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrSignupLinkInvalid
	}
	if err != nil {
		return "", false, err
	}
	return row.Email, sameAs(row, ticket), nil
}

func sameAs(row db.PendingSignup, ticket string) bool {
	return ticket != "" && subtle.ConstantTimeCompare(tokenHash(ticket), row.TicketHash) == 1
}

// ConfirmSignupLink uses a link. In the browser that signed up the link is
// enough; in another one it also needs the password chosen at sign-up, or
// someone who signed up with your address could have you confirm an account
// whose password they know.
func (s *Store) ConfirmSignupLink(ctx context.Context, link, ticket, password string, next NewSession, now time.Time) (Confirmed, error) {
	hash := tokenHash(link)
	// The password is checked before the transaction: hashing takes a moment.
	row, err := s.Queries.PendingSignupByLink(ctx, db.PendingSignupByLinkParams{LinkHash: hash, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Confirmed{}, ErrSignupLinkInvalid
	}
	if err != nil {
		return Confirmed{}, err
	}
	if !sameAs(row, ticket) && subtle.ConstantTimeCompare(hashPassword(password, row.Salt), row.PasswordHash) != 1 {
		return Confirmed{}, ErrSignupWrongPassword
	}
	var done Confirmed
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		held, err := q.LockPendingSignupByLink(ctx, db.LockPendingSignupByLinkParams{LinkHash: hash, Now: now})
		// Used, replaced or signed up again since the look above.
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (held.ID != row.ID || !bytes.Equal(held.PasswordHash, row.PasswordHash)) {
			return ErrSignupLinkInvalid
		}
		if err != nil {
			return err
		}
		done, err = completeSignup(ctx, q, held, next, now)
		return err
	})
	if err != nil {
		return Confirmed{}, err
	}
	return done, nil
}
