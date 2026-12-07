package store

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
	"marktplaats-monitor/internal/mail"
)

// Signing in or up with a code from the email, without a password (#33). An
// AI agent asks for it (/agent/sign-up) and reads the code from the user's
// mail, or the sign-in page that Claude and ChatGPT open does. A new address
// gets an account whose password is random and unknown (password_set false);
// an address with an account gets a code that signs it in. Both get the same
// answer, so it doesn't tell who has an account.
//
// It is a pending sign-up with by_code set: the code is checked with the
// address instead of a browser's ticket, and it has no link. The limits are
// those of sign-up: three codes an hour per address, a minute between two,
// and the tries of each code. Because a code can open an account that
// exists, more stop guessing.
//
// A stranger mustn't be able to use these up for the owner (#109). So the
// codes and wrong codes count per address and network (an IPv4 /24, an IPv6
// /48), with a higher ceiling per address alone; a new code sign-in keeps the
// two codes before it working; the tries of a code count per network too; and
// the brake on everyone's wrong codes only stops checking codes. A network
// that signed in to the address in the last 30 days is known for it: the
// brake and the ceilings per address alone don't stop it there. An admin's account never
// opens with a code: like the reset form, an inbox alone is not enough for it.
const (
	// CodesPerDay and CodesPerNetworkDay: code emails to one address in a
	// day, and from one network to one address.
	CodesPerDay        = 10
	CodesPerNetworkDay = 6
	// WrongCodesPerDay and WrongCodesPerNetworkDay: wrong codes for one
	// address in a day, and from one network for one address.
	WrongCodesPerDay        = 30
	WrongCodesPerNetworkDay = 10
	// WrongCodesPerNetwork: wrong codes from one network in a day, for any
	// address.
	WrongCodesPerNetwork = 50
	// WrongCodesPerHour: everyone's wrong codes together in an hour, an
	// emergency brake well above normal use.
	WrongCodesPerHour = 5000
	// CodeTries and CodeTriesPerNetwork: wrong codes that stop a code
	// sign-in, from all networks and from one. A sign-up's code stops at
	// SignupTries.
	CodeTries           = 15
	CodeTriesPerNetwork = SignupTries
	// knownNetworkFor: a sign-in to an address from a network this recent
	// makes the network known for the address.
	knownNetworkFor = 30 * 24 * time.Hour
)

var (
	// ErrCodeLocked: too many wrong codes for this address or network
	// today, or for everyone this hour. The password still works, and so
	// does Wachtwoord vergeten for an account without one.
	ErrCodeLocked = i18n.E("code.locked")
	// ErrCodeDayLimit: this address had its codes for today.
	ErrCodeDayLimit = i18n.E("code.day_limit")
	// ErrCodePending: a sign-up for an address whose code sign-in is open.
	ErrCodePending = i18n.E("signup.code_pending")
	// ErrCodeTriesUsed: the code sign-in's tries, or this network's, were
	// used up before; nothing was checked, so it isn't a failed sign-in.
	ErrCodeTriesUsed = i18n.E("signup.code_used_up")
)

func codeKey(kind, email string) string { return kind + ":" + strings.ToLower(email) }

// netCodeKey is codeKey for the requests from network only. Its own kind,
// with the network first: an address may hold "|", and must not make the
// key of another address and network (#109).
func netCodeKey(kind, email, network string) string {
	return kind + "-n:" + network + "|" + strings.ToLower(email)
}

// knownKey is the key of a sign-in to email from network: an HMAC under a
// key from the app key, so a copy of the database can't tell the network,
// not even by trying every /24 (#109). A new app key forgets them all, which
// only means a code to type. Its purpose, "known-network", is not the codes'
// (codePurpose), so the two never share a MAC. Without an app key there is
// none: ok is false. keys[0] is under the current key, the one to write; while
// keys change, the previous key's follows, so a known network stays known.
func (s *Store) knownKey(email, network string) (keys []string, ok bool) {
	macs, err := s.Keys.MAC(knownNetworkPurpose, []byte(strings.ToLower(email)+"|"+network))
	if err != nil {
		return nil, false
	}
	for _, m := range macs {
		keys = append(keys, "ok:"+hex.EncodeToString(m[:16]))
	}
	return keys, true
}

// knownNetworkPurpose is the MAC purpose of knownKey.
const knownNetworkPurpose = "known-network"

// isKnown is whether network signed in to email in the last knownNetworkFor.
func (s *Store) isKnown(ctx context.Context, q *db.Queries, email, network string, now time.Time) (bool, error) {
	keys, ok := s.knownKey(email, network)
	if !ok {
		return false, nil
	}
	for _, key := range keys {
		n, err := q.CodeLimit(ctx, db.CodeLimitParams{Key: key, WindowStart: now.Add(-knownNetworkFor)})
		if err != nil || n > 0 {
			return err == nil, err
		}
	}
	return false, nil
}

// codeLimit is a count in code_limits and its ceiling in a window.
type codeLimit struct {
	key    string
	max    int32
	window time.Duration
}

// over reports whether any of limits is reached, without counting.
func over(ctx context.Context, q *db.Queries, limits []codeLimit, now time.Time) (bool, error) {
	for _, l := range limits {
		n, err := q.CodeLimit(ctx, db.CodeLimitParams{Key: l.key, WindowStart: now.Add(-l.window)})
		if err != nil || n >= l.max {
			return err == nil, err
		}
	}
	return false, nil
}

// count counts one more for each of limits.
func count(ctx context.Context, q *db.Queries, limits []codeLimit, now time.Time) error {
	for _, l := range limits {
		if _, err := q.CountCodeLimit(ctx, db.CountCodeLimitParams{Key: l.key, Now: now, WindowStart: now.Add(-l.window)}); err != nil {
			return err
		}
	}
	return nil
}

// sentLimits are the code emails to email from network; a known network
// isn't held to the address's own ceiling.
func sentLimits(email, network string, known bool) []codeLimit {
	limits := []codeLimit{
		{netCodeKey("sent", email, network), CodesPerNetworkDay, 24 * time.Hour},
	}
	if !known {
		limits = append(limits, codeLimit{codeKey("sent", email), CodesPerDay, 24 * time.Hour})
	}
	return limits
}

// netWrong are the wrong codes for email from network, and from network for
// any address.
func netWrong(email, network string) []codeLimit {
	return []codeLimit{
		{netCodeKey("wrong", email, network), WrongCodesPerNetworkDay, 24 * time.Hour},
		{"wrong-net:" + network, WrongCodesPerNetwork, 24 * time.Hour},
	}
}

// wrongLimits are the wrong codes for email from network, the brake apart.
// A known network is held only to its own count for the address: neither
// the address's ceiling nor its network's others can shut it out.
func wrongLimits(email, network string, known bool) []codeLimit {
	all := netWrong(email, network)
	if known {
		return all[:1]
	}
	return append(all, codeLimit{codeKey("wrong", email), WrongCodesPerDay, 24 * time.Hour})
}

// brake is everyone's wrong codes in the hour.
var brake = codeLimit{"wrong:*", WrongCodesPerHour, time.Hour}

// codeLocked reports whether wrong codes closed the code for email, asked
// from network. checking: a code is being checked, which the brake can stop
// too; starting one it can't.
func (s *Store) codeLocked(ctx context.Context, q *db.Queries, email, network string, checking bool, now time.Time) (bool, error) {
	known, err := s.isKnown(ctx, q, email, network, now)
	if err != nil {
		return false, err
	}
	if locked, err := over(ctx, q, wrongLimits(email, network, known), now); err != nil || locked {
		return locked, err
	}
	if !checking || known {
		return false, nil
	}
	return over(ctx, q, []codeLimit{brake}, now)
}

// signupLocked is codeLocked for a sign-up's code: its tab holds a ticket,
// so only this network's wrong codes close it, not strangers' elsewhere.
func signupLocked(ctx context.Context, q *db.Queries, email, network string, now time.Time) (bool, error) {
	return over(ctx, q, netWrong(email, network), now)
}

// countWrongCode counts a wrong code for email from network, in every count,
// once for each code it was checked against.
func countWrongCode(ctx context.Context, q *db.Queries, email, network string, codes int, now time.Time) error {
	for range codes {
		if err := count(ctx, q, append(wrongLimits(email, network, false), brake), now); err != nil {
			return err
		}
	}
	return nil
}

// lockNetwork takes turns on network's wrong codes, which requests for other
// addresses count too: checked and counted by one at a time.
func lockNetwork(ctx context.Context, q *db.Queries, network string) error {
	return q.LockCodeKey(ctx, "wrong-net:"+network)
}

// codeSendAllowed refuses a code email over the limits, without counting
// it: only one that goes out counts (countCodeSent).
func (s *Store) codeSendAllowed(ctx context.Context, q *db.Queries, email, network string, now time.Time) error {
	known, err := s.isKnown(ctx, q, email, network, now)
	if err != nil {
		return err
	}
	if full, err := over(ctx, q, []codeLimit{hourLimit(email, network)}, now); err != nil || full {
		if err == nil {
			err = ErrSignupEmailLimit
		}
		return err
	}
	full, err := over(ctx, q, sentLimits(email, network, known), now)
	if err == nil && full {
		err = ErrCodeDayLimit
	}
	return err
}

// hourLimit is the code emails to email from network in an hour.
func hourLimit(email, network string) codeLimit {
	return codeLimit{netCodeKey("hour", email, network), SignupCodesPerHour, time.Hour}
}

// countCodeSent counts a code email to email. Every code email counts: a
// code sign-in's and a sign-up's, also the one an admin's or a taken
// address's row never sends, so the limits answer the same for every address.
func countCodeSent(ctx context.Context, q *db.Queries, email, network string, now time.Time) error {
	return count(ctx, q, append(sentLimits(email, network, false), hourLimit(email, network)), now)
}

// KnownNetwork notes a sign-in to email from network: for knownNetworkFor
// after the last one, the network is known for the address (#109).
func (s *Store) KnownNetwork(ctx context.Context, email, network string, now time.Time) error {
	keys, ok := s.knownKey(email, network)
	if !ok {
		return nil
	}
	return s.Queries.TouchCodeLimit(ctx, db.TouchCodeLimitParams{Key: keys[0], Now: now})
}

// WrongCodesThisHour is everyone's wrong codes in the brake's hour, for the
// metrics.
func (s *Store) WrongCodesThisHour(ctx context.Context, now time.Time) (int32, error) {
	return s.Queries.CodeLimit(ctx, db.CodeLimitParams{Key: brake.key, WindowStart: now.Add(-brake.window)})
}

// codeGap refuses a code from network for email within SignupResendGap of
// that network's last one; another network's codes don't count, so the
// answer tells nothing of them (#109).
func codeGap(ctx context.Context, q *db.Queries, email, network string, now time.Time) error {
	key := netCodeKey("gap", email, network)
	n, err := q.CodeLimit(ctx, db.CodeLimitParams{Key: key, WindowStart: now.Add(-SignupResendGap)})
	if err != nil || n == 0 {
		return err
	}
	since, err := q.CodeLimitSince(ctx, db.CodeLimitSinceParams{Key: key, Now: now})
	if err != nil {
		return err
	}
	return ErrSignupResendWait{Seconds: int(since.Add(SignupResendGap).Sub(now).Seconds()) + 1}
}

// countCodeGap starts the gap after a code from network for email.
func countCodeGap(ctx context.Context, q *db.Queries, email, network string, now time.Time) error {
	return count(ctx, q, []codeLimit{{netCodeKey("gap", email, network), 1, SignupResendGap}}, now)
}

// CodeStart is what asks for a code.
type CodeStart struct {
	Email string
	Lang  i18n.Lang
	// Agent is the AI agent that asked, as it named itself, or "".
	Agent string
	// Web: the sign-in page asked, not an agent.
	Web bool
	// Network is the asking client's network, for the limit on wrong codes.
	Network string
}

// CodeDone is a code sign-in whose code was right.
type CodeDone struct {
	User, Email string
	// New: the code made the account.
	New bool
}

// StartCodeSignIn makes the code sign-in for in.Email and queues its email.
// An open code sign-in for the address gets one more code and keeps the two
// before it, so a stranger's start doesn't stop the owner's code (#109). An
// open sign-up of an address without an account stays too, and this sends
// nothing: its code is in the inbox. Any other sign-up is replaced. While
// email is off it is ErrMailOff.
func (s *Store) StartCodeSignIn(ctx context.Context, in CodeStart, now time.Time) error {
	if s.MailOff {
		return ErrMailOff
	}
	email := strings.TrimSpace(in.Email)
	_, ticketHash, err := newResetToken()
	if err != nil {
		return err
	}
	code, _, codeHash, linkHash, err := s.newSignupSecrets()
	if err != nil {
		return err
	}
	// The password of a new account: random, so nobody knows it.
	salt, err := randomBytes(16)
	if err != nil {
		return err
	}
	hash, err := randomBytes(32)
	if err != nil {
		return err
	}
	// On its own, before any lock: it mustn't hold counts others wait for.
	if err := s.Queries.DeleteOldCodeLimits(ctx, db.DeleteOldCodeLimitsParams{Before: now.Add(-48 * time.Hour), KnownBefore: now.Add(-knownNetworkFor)}); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.DeleteOldPendingSignups(ctx, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		if err := q.LockEmailAddress(ctx, email); err != nil {
			return err
		}
		if locked, err := s.codeLocked(ctx, q, email, in.Network, false, now); err != nil || locked {
			if err == nil {
				err = ErrCodeLocked
			}
			return err
		}
		if err := codeGap(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		// The account first, then the pending sign-up: the order StartSignup uses.
		account, err := q.LockAccountForSignup(ctx, email)
		existing := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		known, err := s.isKnown(ctx, q, email, in.Network, now)
		if err != nil {
			return err
		}
		sent, first := int32(1), now
		old, err := q.LockPendingSignupByEmail(ctx, email)
		keep := false
		switch {
		case err == nil:
			if !old.ByCode && !old.Existing && stillOpen(old, now) == nil {
				return nil
			}
			// Its codes still count, kept or replaced; a known network isn't
			// held to the address's hour.
			if old.FirstSentAt.After(now.Add(-time.Hour)) {
				if old.CodesSent >= SignupCodesPerAddressHour && !known {
					return ErrSignupEmailLimit
				}
				sent, first = old.CodesSent+1, old.FirstSentAt
			}
			keep = old.ByCode && codeOpen(old, now) == nil
			if !keep {
				if err := q.DeletePendingSignup(ctx, old.ID); err != nil {
					return err
				}
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if err := s.codeSendAllowed(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		id := old.ID
		if keep {
			// A new code gives this network its tries again; the day's
			// wrong codes still count.
			if err := q.DeleteCodeLimit(ctx, triesKey(old.ID, in.Network)); err != nil {
				return err
			}
			// The row's own salt, so its older codes and this one sit together.
			var hash []byte
			if hash, err = s.codeHash(old.LinkHash, code); err != nil {
				return err
			}
			err = q.AddCodeSignInCode(ctx, db.AddCodeSignInCodeParams{
				ID: old.ID, CodeHash: hash, Existing: existing, Language: string(in.Lang), Agent: in.Agent,
				CodesSent: sent, FirstSentAt: first, LastSentAt: now, ExpiresAt: now.Add(SignupLifetime),
			})
		} else {
			id, err = q.CreatePendingSignup(ctx, db.CreatePendingSignupParams{
				Email: email, Existing: existing, TicketHash: ticketHash, Salt: salt, PasswordHash: hash,
				CodeHash: codeHash, LinkHash: linkHash, Language: string(in.Lang),
				CodesSent: sent, FirstSentAt: first, LastSentAt: now, CreatedAt: now, ExpiresAt: now.Add(SignupLifetime),
				ByCode: true, Agent: in.Agent,
			})
		}
		if err != nil {
			return err
		}
		if err := countCodeSent(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		if err := countCodeGap(ctx, q, email, in.Network, now); err != nil {
			return err
		}
		if existing && account.Role == RoleAdmin {
			// The same answer, but no code: an admin signs in with the
			// password. The budget counts it as a code, so it can't tell.
			return s.countMailBudget(ctx, q, MailPublic, now)
		}
		message := mail.CodeSignIn(in.Lang, code, existing, in.Web, in.Agent)
		return s.queueSignupEmail(ctx, q, id, email, mail.KindSignupCode, message, now, now.Add(SignupLifetime))
	})
}

// codeOpen is stillOpen for a code sign-in, whose codes stop at CodeTries.
func codeOpen(row db.PendingSignup, now time.Time) error {
	switch {
	case row.DoneAt != nil:
		return ErrSignupDone
	case !row.ExpiresAt.After(now):
		return ErrSignupExpired
	case row.WrongTries >= CodeTries:
		return ErrCodeTriesUsed
	}
	return nil
}

// liveCodes is how many codes of row a code is checked against: a wrong one
// counts once for each, so three codes don't make guessing easier.
func liveCodes(row db.PendingSignup, now time.Time) int {
	n := 1
	for i := range row.OldCodeHashes {
		if i < len(row.OldCodeSentAt) && row.OldCodeSentAt[i].Add(SignupLifetime).After(now) {
			n++
		}
	}
	return n
}

// codesMatch is whether code is the code sign-in's newest code or one of the
// two before it that is less than SignupLifetime old. Each is checked the same
// way (Store.codeMatches, #113), so the time doesn't tell which matched.
func (s *Store) codesMatch(row db.PendingSignup, code string, now time.Time) (bool, error) {
	match, err := s.codeMatches(row.LinkHash, code, row.CodeHash)
	if err != nil {
		return false, err
	}
	for i, old := range row.OldCodeHashes {
		same, err := s.codeMatches(row.LinkHash, code, old)
		if err != nil {
			return false, err
		}
		if i < len(row.OldCodeSentAt) && row.OldCodeSentAt[i].Add(SignupLifetime).After(now) {
			match = match || same
		}
	}
	return match, nil
}

// triesKey counts the wrong codes from network for the code sign-in id.
func triesKey(id, network string) string { return "tries:" + id + "|" + network }

// VerifyCodeSignIn checks the code for email. The right one makes the account
// if the address has none, then calls finish in the same transaction, which
// makes a session or a key. A wrong one is ErrSignupCodeWrong, and the last
// wrong one ErrSignupUsedUp. A blocked account is ErrAccountBlocked and a
// deleted one ErrAccountDeleted: the code proved the inbox, so saying so is safe.
func (s *Store) VerifyCodeSignIn(ctx context.Context, email, code, network string, finish func(ctx context.Context, q *db.Queries, user string) error, now time.Time) (CodeDone, error) {
	email = strings.TrimSpace(email)
	var done CodeDone
	var wrong error
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		q := db.New(tx)
		// The address, the account, then the pending sign-up: the order the
		// starts use, so none acts on an account this makes meanwhile.
		if err := q.LockEmailAddress(ctx, email); err != nil {
			return err
		}
		if _, err := q.LockAccountForSignup(ctx, email); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		row, err := q.LockCodeSignIn(ctx, email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSignupGone
		}
		if err != nil {
			return err
		}
		if err := codeOpen(row, now); err != nil {
			return err
		}
		if err := lockNetwork(ctx, q, network); err != nil {
			return err
		}
		if locked, err := s.codeLocked(ctx, q, row.Email, network, true, now); err != nil || locked {
			if err == nil {
				err = ErrCodeLocked
			}
			return err
		}
		// This network's tries of this sign-in: another's don't use them up.
		netTries := codeLimit{triesKey(row.ID, network), CodeTriesPerNetwork, 24 * time.Hour}
		if used, err := over(ctx, q, []codeLimit{netTries}, now); err != nil || used {
			if err == nil {
				err = ErrCodeTriesUsed
			}
			return err
		}
		right, err := s.codesMatch(row, strings.ReplaceAll(strings.TrimSpace(code), " ", ""), now)
		if err != nil {
			return err
		}
		if !right {
			codes := liveCodes(row, now)
			var tries, n int32
			for range codes {
				if tries, err = q.WrongSignupCode(ctx, row.ID); err != nil {
					return err
				}
				if n, err = q.CountCodeLimit(ctx, db.CountCodeLimitParams{Key: netTries.key, Now: now, WindowStart: now.Add(-netTries.window)}); err != nil {
					return err
				}
			}
			if err := countWrongCode(ctx, q, row.Email, network, codes, now); err != nil {
				return err
			}
			// Kept: the try counts. The error goes out after the commit.
			if left := min(CodeTries-int(tries), CodeTriesPerNetwork-int(n)); left > 0 {
				wrong = ErrSignupCodeWrong{TriesLeft: left}
			} else {
				wrong = ErrSignupUsedUp
			}
			return nil
		}
		account, err := q.AccountForCodeSignIn(ctx, row.Email)
		switch {
		case err == nil:
			if account.BlockedAt != nil {
				return ErrAccountBlocked
			}
			if account.DeletedAt != nil {
				return ErrAccountDeleted
			}
			if account.Role == RoleAdmin {
				return ErrAdminCode
			}
			done = CodeDone{User: account.ID, Email: row.Email}
		case errors.Is(err, pgx.ErrNoRows):
			user, err := q.CreateCodeUser(ctx, db.CreateCodeUserParams{Email: row.Email, Salt: row.Salt, PasswordHash: row.PasswordHash, Language: row.Language})
			if errors.Is(err, pgx.ErrNoRows) {
				// Held by another account's undo link (#17).
				return ErrAccountExists
			}
			if err != nil {
				return err
			}
			done = CodeDone{User: user, Email: row.Email, New: true}
		default:
			return err
		}
		if err := q.SignupDone(ctx, db.SignupDoneParams{ID: row.ID, Now: &now}); err != nil {
			return err
		}
		if err := q.CancelSignupEmails(ctx, db.CancelSignupEmailsParams{SignupID: &row.ID, Now: &now}); err != nil {
			return err
		}
		if err := finish(ctx, q, done.User); err != nil {
			return err
		}
		return q.SetLastSignIn(ctx, db.SetLastSignInParams{ID: done.User, Now: &now})
	})
	if err != nil {
		return CodeDone{}, err
	}
	if wrong != nil {
		return CodeDone{}, wrong
	}
	return done, nil
}

var (
	// ErrPasswordSet is a first password for an account that has one.
	ErrPasswordSet = i18n.E("code.password_set")
	// ErrAdminCode: an admin's account doesn't open with a code.
	ErrAdminCode = i18n.E("code.admin")
)

// SetFirstPassword gives an account made with a code its first password, and
// tells its address, as a changed password does. Its sessions and keys stay:
// nobody else could have known the old one, which was random. A password is
// a way back in, so session must have proved it's the owner (#107): else
// ErrReauthNeeded. An account with a password is ErrPasswordSet.
func (s *Store) SetFirstPassword(ctx context.Context, user string, session []byte, p PasswordHash, site string, now time.Time) error {
	if p.hash == nil {
		return errors.New("password not hashed")
	}
	return s.WithReauth(ctx, user, session, now, func(q *db.Queries, account db.LockAccountRow) error {
		n, err := q.SetFirstPassword(ctx, db.SetFirstPasswordParams{ID: user, Salt: p.salt, PasswordHash: p.hash})
		if err == nil && n == 0 {
			err = ErrPasswordSet
		}
		if err != nil {
			return err
		}
		message := mail.PasswordChanged(parseLang(account.Language), account.Email, site, now, account.Role == RoleAdmin, true)
		return s.queueEmail(ctx, q, user, account.Email, mail.KindPasswordChanged, message, now, now.Add(accountEmailLifetime))
	})
}

// CodeSession is a finish for VerifyCodeSignIn that signs this browser in
// with next.
func CodeSession(next NewSession) func(ctx context.Context, q *db.Queries, user string) error {
	return func(ctx context.Context, q *db.Queries, user string) error {
		return q.CreateSession(ctx, db.CreateSessionParams{TokenHash: next.Hash, UserID: &user, CreatedAt: next.CreatedAt, ExpiresAt: next.ExpiresAt})
	}
}
