package store

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// Anyone can create an account with an email and password. Every account has a
// role: admins manage the shared Telegram, AI and Marktplaats connections
// and have no limit on their products; other accounts only see their own product
// watches. A role changes only with the make-admin and remove-admin commands
// (roles.go).
const (
	RoleAdmin = "admin"
	RoleUser  = "user"

	minAccountPassword = 10
	passwordRounds     = 600_000
)

var (
	ErrAccountExists = i18n.E("account.exists")
	// ErrAccountBlocked answers only the right password of a blocked account:
	// a wrong one gets what every wrong password gets.
	ErrAccountBlocked = i18n.E("account.blocked")
	// No spaces, and none of the characters that would make an address with a
	// display name or a group, such as "x"<someone@example.com>: emails go to
	// exactly what the account holds (#16).
	emailPattern = regexp.MustCompile(`^[^\s@<>"(),;:\[\]\\]+@[^\s@<>"(),;:\[\]\\]+\.[^\s@<>"(),;:\[\]\\]+$`)
	// Used for unknown emails, so a wrong email takes as long as a wrong password.
	dummySalt = make([]byte, 16)
)

// Account is who a request runs as. The role comes from the database on every
// request, so a change takes effect at once.
type Account struct {
	ID    string `json:"-"`
	Email string `json:"email"`
	Role  string `json:"role"`
	// Language is "nl" or "en": the app, the alerts and the emails use it.
	Language i18n.Lang `json:"language"`
}

// Admin reports whether the account may manage what all accounts share.
func (a Account) Admin() bool { return a.Role == RoleAdmin }

// passwordHashes counts the password hashes this process has run. Each one is
// 600,000 rounds, so the tests check that a route refuses before it hashes.
var passwordHashes atomic.Int64

// PasswordHashes returns how many password hashes this process has run.
func PasswordHashes() int64 { return passwordHashes.Load() }

func hashPassword(password string, salt []byte) []byte {
	passwordHashes.Add(1)
	key, err := pbkdf2.Key(sha256.New, password, salt, passwordRounds, 32)
	if err != nil {
		panic(err) // Only fails for invalid lengths, which are constants here.
	}
	return key
}

// ValidEmail reports whether email looks like an address, as sign-up checks it.
func ValidEmail(email string) bool {
	return len(email) <= 254 && emailPattern.MatchString(email)
}

// CreateAccount makes an account at once, without a confirmed address. Only
// tests use it: sign-up goes through StartSignup and its code or link (#18).
func (s *Store) CreateAccount(email, password string, lang i18n.Lang) (string, error) {
	email = strings.TrimSpace(email)
	if !ValidEmail(email) {
		return "", i18n.E("account.email_invalid")
	}
	hashed, err := HashNewPassword(password)
	if err != nil {
		return "", err
	}
	id, err := s.Queries.CreateUser(context.Background(), db.CreateUserParams{Email: email, Salt: hashed.salt, PasswordHash: hashed.hash, Language: string(lang)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrAccountExists
	}
	return id, err
}

// CheckAccount returns the user ID for a correct email and password.
func (s *Store) CheckAccount(email, password string) (string, bool) {
	in, ok := s.CheckSignIn(email, password)
	return in.ID, ok
}

// SignIn is a sign-in with the right password.
type SignIn struct {
	ID string
	// Hash is the password hash it checked: sign-in only starts a session
	// while that is still the account's (CreateSessionIfPassword), so a reset
	// that ran meanwhile wins.
	Hash []byte
	// DeletedAt is when the account was deleted (#17), or nil. Signing in
	// then offers to restore it.
	DeletedAt *time.Time
	// BlockedAt is when an admin blocked the account, or nil. Signing in is
	// then refused, with ErrAccountBlocked.
	BlockedAt *time.Time
}

// CheckSignIn checks an email and password. A wrong one takes as long for an
// address without an account.
func (s *Store) CheckSignIn(email, password string) (SignIn, bool) {
	user, err := s.Queries.UserByEmail(context.Background(), strings.TrimSpace(email))
	if err != nil {
		hashPassword(password, dummySalt)
		return SignIn{}, false
	}
	if subtle.ConstantTimeCompare(hashPassword(password, user.Salt), user.PasswordHash) != 1 {
		return SignIn{}, false
	}
	return SignIn{ID: user.ID, Hash: user.PasswordHash, DeletedAt: user.DeletedAt, BlockedAt: user.BlockedAt}, true
}

// SetLanguage saves the language of account id.
func (s *Store) SetLanguage(ctx context.Context, id string, lang i18n.Lang) error {
	n, err := s.Queries.SetUserLanguage(ctx, db.SetUserLanguageParams{ID: id, Language: string(lang)})
	if err == nil && n == 0 {
		err = errors.New("account not found")
	}
	return err
}

// WatchLanguage is the language of the account this store's watch belongs
// to, for its alerts. Dutch before the watch exists.
func (s *Store) WatchLanguage(ctx context.Context) (i18n.Lang, error) {
	if s.WatchID == "" {
		return i18n.Default, nil
	}
	lang, err := s.Queries.WatchLanguage(ctx, s.WatchID)
	return parseLang(lang), err
}

func parseLang(s string) i18n.Lang {
	lang, _ := i18n.Parse(s)
	return lang
}
