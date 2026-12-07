package store

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"

	"marktplaats-monitor/internal/db"
	"marktplaats-monitor/internal/i18n"
)

// The networks of the owner and a stranger (#109).
const (
	ownNet      = "192.0.2.0/24"
	strangerNet = "198.51.100.0/24"
)

var sixDigits = regexp.MustCompile(`\d{6}`)

// newestCode is the code in the newest code email to address.
func newestCode(t *testing.T, s *Store, address string) string {
	t.Helper()
	var subject string
	if err := s.DB.QueryRow(t.Context(), `SELECT subject FROM emails WHERE address = $1 AND kind = 'signup_code' ORDER BY created_at DESC LIMIT 1`, address).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	return sixDigits.FindString(subject)
}

func startCode(t *testing.T, s *Store, email, network string, now time.Time) {
	t.Helper()
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: email, Lang: i18n.NL, Network: network}, now); err != nil {
		t.Fatalf("start from %s: %v", network, err)
	}
}

func verifyCode(s *Store, email, code, network string, now time.Time) error {
	_, err := s.VerifyCodeSignIn(context.Background(), email, code, network, func(context.Context, *db.Queries, string) error { return nil }, now)
	return err
}

// otherThan is a six-digit code that isn't one of codes.
func otherThan(codes ...string) string {
	for _, c := range []string{"000000", "111111", "222222", "333333", "444444"} {
		taken := false
		for _, code := range codes {
			taken = taken || c == code
		}
		if !taken {
			return c
		}
	}
	panic("no free code")
}

func mustKnownKey(t *testing.T, s *Store, email, network string) string {
	t.Helper()
	keys, ok := s.knownKey(email, network)
	if !ok {
		t.Fatal("no app key")
	}
	return keys[0]
}

func limitCount(t *testing.T, s *Store, key string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(t.Context(), `SELECT coalesce((SELECT count FROM code_limits WHERE key = $1), 0)`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAStrangersCodeKeepsTheOwnersCode(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "ik@voorbeeld.nl", ownNet, now)
	mine := newestCode(t, s, "ik@voorbeeld.nl")
	// Another network has no minute to wait for the owner's code.
	startCode(t, s, "ik@voorbeeld.nl", strangerNet, now.Add(10*time.Second))
	if err := verifyCode(s, "ik@voorbeeld.nl", mine, ownNet, now.Add(20*time.Second)); err != nil {
		t.Fatalf("the owner's code after a stranger's: %v", err)
	}
}

func TestAFourthCodeDropsTheOldest(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	var codes []string
	// All four within the hour: the fourth from another network, so its
	// three an hour don't stop it.
	for i, at := range []time.Duration{0, 2 * time.Minute, 4 * time.Minute, 6 * time.Minute} {
		network := ownNet
		if i == 3 {
			network = strangerNet
		}
		startCode(t, s, "vier@voorbeeld.nl", network, now.Add(at))
		codes = append(codes, newestCode(t, s, "vier@voorbeeld.nl"))
	}
	later := now.Add(7 * time.Minute)
	if codes[0] != codes[1] && codes[0] != codes[2] && codes[0] != codes[3] {
		var wrong ErrSignupCodeWrong
		if err := verifyCode(s, "vier@voorbeeld.nl", codes[0], ownNet, later); !errors.As(err, &wrong) {
			t.Fatalf("the first code after three more: %v", err)
		}
	}
	if err := verifyCode(s, "vier@voorbeeld.nl", codes[1], ownNet, later); err != nil {
		t.Fatalf("the oldest code kept: %v", err)
	}
}

func TestCodeSendLimitsPerNetwork(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	execSQL(t, s, `INSERT INTO code_limits (key, count, since) VALUES ('sent-n:`+strangerNet+`|vol@voorbeeld.nl', $1, $2)`, CodesPerNetworkDay, now)
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "vol@voorbeeld.nl", Lang: i18n.NL, Network: strangerNet}, now); !errors.Is(err, ErrCodeDayLimit) {
		t.Fatalf("the stranger's network past its codes: %v", err)
	}
	// Refused, so not counted.
	if n := limitCount(t, s, "sent:vol@voorbeeld.nl"); n != 0 {
		t.Fatalf("a refused code counted: %d", n)
	}
	startCode(t, s, "vol@voorbeeld.nl", ownNet, now)
	if n := limitCount(t, s, "sent:vol@voorbeeld.nl"); n != 1 {
		t.Fatalf("codes sent: %d", n)
	}
	// The address's own day stops every network.
	execSQL(t, s, `UPDATE code_limits SET count = $1 WHERE key = 'sent:vol@voorbeeld.nl'`, CodesPerDay)
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "vol@voorbeeld.nl", Lang: i18n.NL, Network: "203.0.113.0/24"}, now.Add(2*time.Minute)); !errors.Is(err, ErrCodeDayLimit) {
		t.Fatalf("past the address's codes: %v", err)
	}
}

func TestWrongCodeLimits(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "raad@voorbeeld.nl", ownNet, now)
	code := newestCode(t, s, "raad@voorbeeld.nl")
	wrong := otherThan(code)
	// A network's five tries of this sign-in, then that network is done.
	for i := range CodeTriesPerNetwork {
		err := verifyCode(s, "raad@voorbeeld.nl", wrong, strangerNet, now.Add(time.Second))
		var w ErrSignupCodeWrong
		if i < CodeTriesPerNetwork-1 && (!errors.As(err, &w) || w.TriesLeft != CodeTriesPerNetwork-1-i) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
		if i == CodeTriesPerNetwork-1 && !errors.Is(err, ErrSignupUsedUp) {
			t.Fatalf("the last wrong code: %v", err)
		}
	}
	if err := verifyCode(s, "raad@voorbeeld.nl", code, strangerNet, now.Add(time.Second)); !errors.Is(err, ErrCodeTriesUsed) {
		t.Fatalf("the right code from the used-up network: %v", err)
	}
	// The owner's network still has its own.
	if err := verifyCode(s, "raad@voorbeeld.nl", code, ownNet, now.Add(time.Second)); err != nil {
		t.Fatalf("the owner after a stranger's tries: %v", err)
	}
	if n := limitCount(t, s, "wrong:raad@voorbeeld.nl"); n != CodeTriesPerNetwork {
		t.Fatalf("wrong codes counted: %d", n)
	}

	// The sign-in's tries from every network together stop at CodeTries.
	startCode(t, s, "alle@voorbeeld.nl", ownNet, now)
	code = newestCode(t, s, "alle@voorbeeld.nl")
	wrong = otherThan(code)
	for n := range CodeTries / CodeTriesPerNetwork {
		for range CodeTriesPerNetwork {
			_ = verifyCode(s, "alle@voorbeeld.nl", wrong, "10.0."+string(rune('0'+n))+".0/24", now.Add(time.Second))
		}
	}
	if err := verifyCode(s, "alle@voorbeeld.nl", code, ownNet, now.Add(time.Second)); !errors.Is(err, ErrCodeTriesUsed) {
		t.Fatalf("after %d wrong codes: %v", CodeTries, err)
	}

	// A network's wrong codes for an address lock it out of that address.
	startCode(t, s, "dicht@voorbeeld.nl", ownNet, now)
	code = newestCode(t, s, "dicht@voorbeeld.nl")
	execSQL(t, s, `INSERT INTO code_limits (key, count, since) VALUES ('wrong-n:`+strangerNet+`|dicht@voorbeeld.nl', $1, $2)`, WrongCodesPerNetworkDay, now)
	if err := verifyCode(s, "dicht@voorbeeld.nl", code, strangerNet, now.Add(time.Second)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("a locked network: %v", err)
	}
	if err := verifyCode(s, "dicht@voorbeeld.nl", code, ownNet, now.Add(time.Second)); err != nil {
		t.Fatalf("another network: %v", err)
	}
}

func TestTheBrakeLetsAKnownNetworkThrough(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	execSQL(t, s, `INSERT INTO code_limits (key, count, since) VALUES ('wrong:*', $1, $2)`, WrongCodesPerHour, now)
	// Starting still works; checking doesn't, but from a known network.
	startCode(t, s, "rem@voorbeeld.nl", ownNet, now)
	code := newestCode(t, s, "rem@voorbeeld.nl")
	if err := verifyCode(s, "rem@voorbeeld.nl", code, strangerNet, now.Add(time.Second)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("an unknown network at the brake: %v", err)
	}
	// Known for another address isn't enough.
	if err := s.KnownNetwork(t.Context(), "ander@voorbeeld.nl", ownNet, now); err != nil {
		t.Fatal(err)
	}
	if err := verifyCode(s, "rem@voorbeeld.nl", code, ownNet, now.Add(time.Second)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("a network known for another address: %v", err)
	}
	if err := s.KnownNetwork(t.Context(), "Rem@voorbeeld.nl", ownNet, now); err != nil {
		t.Fatal(err)
	}
	if err := verifyCode(s, "rem@voorbeeld.nl", code, ownNet, now.Add(time.Second)); err != nil {
		t.Fatalf("a known network at the brake: %v", err)
	}
	if n, err := s.WrongCodesThisHour(t.Context(), now.Add(time.Second)); err != nil || n != WrongCodesPerHour {
		t.Fatalf("wrong codes this hour: %d %v", n, err)
	}
	// Only an HMAC of the address and network is kept.
	if mustKnownKey(t, s, "rem@voorbeeld.nl", ownNet) == mustKnownKey(t, s, "rem@voorbeeld.nl", strangerNet) {
		t.Fatal("two networks share a key")
	}
	if n := limitCount(t, s, mustKnownKey(t, s, "rem@voorbeeld.nl", ownNet)); n != 1 {
		t.Fatalf("known network: %d", n)
	}
	// Each sign-in moves it on: it counts from the last one.
	later := now.Add(20 * 24 * time.Hour)
	if err := s.KnownNetwork(t.Context(), "rem@voorbeeld.nl", ownNet, later); err != nil {
		t.Fatal(err)
	}
	if known, err := s.isKnown(t.Context(), s.Queries, "rem@voorbeeld.nl", ownNet, now.Add(40*24*time.Hour)); err != nil || !known {
		t.Fatalf("known 20 days after the last sign-in: %v %v", known, err)
	}
}

func TestAKnownNetworkPassesTheAddressCeiling(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	execSQL(t, s, `INSERT INTO code_limits (key, count, since) VALUES ('sent:bekend@voorbeeld.nl', $1, $2)`, CodesPerDay, now)
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "bekend@voorbeeld.nl", Lang: i18n.NL, Network: strangerNet}, now); !errors.Is(err, ErrCodeDayLimit) {
		t.Fatalf("a stranger past the address's codes: %v", err)
	}
	if err := s.KnownNetwork(t.Context(), "bekend@voorbeeld.nl", ownNet, now); err != nil {
		t.Fatal(err)
	}
	startCode(t, s, "bekend@voorbeeld.nl", ownNet, now)
	execSQL(t, s, `INSERT INTO code_limits (key, count, since) VALUES ('wrong:bekend@voorbeeld.nl', $1, $2)`, WrongCodesPerDay, now)
	if err := verifyCode(s, "bekend@voorbeeld.nl", newestCode(t, s, "bekend@voorbeeld.nl"), strangerNet, now.Add(time.Second)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("a stranger past the address's wrong codes: %v", err)
	}
	if err := verifyCode(s, "bekend@voorbeeld.nl", newestCode(t, s, "bekend@voorbeeld.nl"), ownNet, now.Add(time.Second)); err != nil {
		t.Fatalf("the known network past the address's wrong codes: %v", err)
	}
}

func TestASignUpKeepsAnOpenCodeSignIn(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "ik@voorbeeld.nl", ownNet, now)
	mine := newestCode(t, s, "ik@voorbeeld.nl")
	password, _ := HashNewPassword("long enough pw")
	if _, err := s.StartSignup(t.Context(), SignupStart{Email: "ik@voorbeeld.nl", Password: password, Lang: i18n.NL, Network: strangerNet}, testSite, now.Add(time.Second)); !errors.Is(err, ErrCodePending) {
		t.Fatalf("a sign-up over an open code sign-in: %v", err)
	}
	if err := verifyCode(s, "ik@voorbeeld.nl", mine, ownNet, now.Add(2*time.Second)); err != nil {
		t.Fatalf("the owner's code after a stranger's sign-up: %v", err)
	}
}

func TestCodesPerHourCountPerNetwork(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for i := range SignupCodesPerHour {
		startCode(t, s, "uur@voorbeeld.nl", strangerNet, now.Add(time.Duration(2*i)*time.Minute))
	}
	at := now.Add(time.Duration(2*SignupCodesPerHour) * time.Minute)
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "uur@voorbeeld.nl", Lang: i18n.NL, Network: strangerNet}, at); !errors.Is(err, ErrSignupEmailLimit) {
		t.Fatalf("a network past its codes of the hour: %v", err)
	}
	startCode(t, s, "uur@voorbeeld.nl", ownNet, at)
	if err := verifyCode(s, "uur@voorbeeld.nl", newestCode(t, s, "uur@voorbeeld.nl"), ownNet, at.Add(time.Second)); err != nil {
		t.Fatalf("the owner's code: %v", err)
	}
}

func TestANewCodeGivesTheNetworkItsTriesAgain(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "typ@voorbeeld.nl", ownNet, now)
	wrong := otherThan(newestCode(t, s, "typ@voorbeeld.nl"))
	for range CodeTriesPerNetwork {
		_ = verifyCode(s, "typ@voorbeeld.nl", wrong, ownNet, now.Add(time.Second))
	}
	later := now.Add(2 * time.Minute)
	startCode(t, s, "typ@voorbeeld.nl", ownNet, later)
	if err := verifyCode(s, "typ@voorbeeld.nl", newestCode(t, s, "typ@voorbeeld.nl"), ownNet, later.Add(time.Second)); err != nil {
		t.Fatalf("the new code after five wrong ones: %v", err)
	}
}

func TestAnOlderCodeWorksItsOwnHour(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "oud@voorbeeld.nl", ownNet, now)
	first := newestCode(t, s, "oud@voorbeeld.nl")
	startCode(t, s, "oud@voorbeeld.nl", ownNet, now.Add(30*time.Minute))
	second := newestCode(t, s, "oud@voorbeeld.nl")
	if first == second {
		t.Skip("the same code twice")
	}
	var wrong ErrSignupCodeWrong
	if err := verifyCode(s, "oud@voorbeeld.nl", first, ownNet, now.Add(61*time.Minute)); !errors.As(err, &wrong) {
		t.Fatalf("the first code past its hour: %v", err)
	}
	if err := verifyCode(s, "oud@voorbeeld.nl", second, ownNet, now.Add(61*time.Minute)); err != nil {
		t.Fatalf("the second code in its hour: %v", err)
	}
}

func TestWrongSignupCodesCount(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	password, _ := HashNewPassword("long enough pw")
	ticket, err := s.StartSignup(t.Context(), SignupStart{Email: "nieuw@voorbeeld.nl", Password: password, Lang: i18n.NL, Network: ownNet}, testSite, now)
	if err != nil {
		t.Fatal(err)
	}
	code := newestCode(t, s, "nieuw@voorbeeld.nl")
	var wrong ErrSignupCodeWrong
	if _, err := s.VerifySignupCode(t.Context(), ticket, otherThan(code), ownNet, nextSession(1, now), now.Add(time.Second)); !errors.As(err, &wrong) {
		t.Fatalf("wrong code: %v", err)
	}
	if n := limitCount(t, s, "wrong:nieuw@voorbeeld.nl"); n != 1 {
		t.Fatalf("wrong sign-up codes counted: %d", n)
	}
	if n := limitCount(t, s, "sent:nieuw@voorbeeld.nl"); n != 1 {
		t.Fatalf("sign-up codes counted: %d", n)
	}
	// Strangers' wrong codes elsewhere don't close the sign-up's tab.
	execSQL(t, s, `UPDATE code_limits SET count = $1 WHERE key = 'wrong:nieuw@voorbeeld.nl'`, WrongCodesPerDay)
	execSQL(t, s, `UPDATE code_limits SET count = $1 WHERE key = 'wrong:*'`, WrongCodesPerHour)
	var still ErrSignupCodeWrong
	if _, err := s.VerifySignupCode(t.Context(), ticket, otherThan(code), ownNet, nextSession(2, now), now.Add(2*time.Second)); !errors.As(err, &still) {
		t.Fatalf("past the address's and everyone's wrong codes: %v", err)
	}
	// This network's do.
	execSQL(t, s, `UPDATE code_limits SET count = $1 WHERE key = 'wrong-n:`+ownNet+`|nieuw@voorbeeld.nl'`, WrongCodesPerNetworkDay)
	if _, err := s.VerifySignupCode(t.Context(), ticket, code, ownNet, nextSession(3, now), now.Add(3*time.Second)); !errors.Is(err, ErrCodeLocked) {
		t.Fatalf("past the network's wrong codes: %v", err)
	}
}

// Sign-ups and code sign-ins for one address at once take turns: no
// deadlock, no unique violation (#109).
func TestCodeStartsAtOnce(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	password, _ := HashNewPassword("long enough pw")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		network := "10.1." + string(rune('0'+i)) + ".0/24"
		wg.Go(func() {
			if i%2 == 0 {
				_, errs[i] = s.StartSignup(context.Background(), SignupStart{Email: "druk@voorbeeld.nl", Password: password, Lang: i18n.NL, Network: network}, testSite, now)
			} else {
				errs[i] = s.StartCodeSignIn(context.Background(), CodeStart{Email: "druk@voorbeeld.nl", Lang: i18n.NL, Network: network}, now)
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		var wait ErrSignupResendWait
		if err != nil && !errors.Is(err, ErrSignupEmailLimit) && !errors.Is(err, ErrCodeDayLimit) && !errors.Is(err, ErrCodePending) && !errors.As(err, &wait) {
			t.Errorf("start %d: %v", i, err)
		}
	}
}

func TestAKnownNetworkPassesTheAddressHour(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	startCode(t, s, "druk@voorbeeld.nl", strangerNet, now)
	execSQL(t, s, `UPDATE pending_signups SET codes_sent = $1 WHERE email = 'druk@voorbeeld.nl'`, SignupCodesPerAddressHour)
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "druk@voorbeeld.nl", Lang: i18n.NL, Network: ownNet}, now.Add(time.Second)); !errors.Is(err, ErrSignupEmailLimit) {
		t.Fatalf("past the address's hour: %v", err)
	}
	if err := s.KnownNetwork(t.Context(), "druk@voorbeeld.nl", ownNet, now); err != nil {
		t.Fatal(err)
	}
	startCode(t, s, "druk@voorbeeld.nl", ownNet, now.Add(2*time.Second))
}

// A wrong code counts once for every code it was checked against, so three
// codes don't make guessing easier.
func TestAWrongCodeCountsPerLiveCode(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	var codes []string
	for i := range 3 {
		startCode(t, s, "drie@voorbeeld.nl", ownNet, now.Add(time.Duration(2*i)*time.Minute))
		codes = append(codes, newestCode(t, s, "drie@voorbeeld.nl"))
	}
	at := now.Add(5 * time.Minute)
	var wrong ErrSignupCodeWrong
	if err := verifyCode(s, "drie@voorbeeld.nl", otherThan(codes...), strangerNet, at); !errors.As(err, &wrong) || wrong.TriesLeft != CodeTriesPerNetwork-3 {
		t.Fatalf("a wrong code against three: %v", err)
	}
	if n := limitCount(t, s, "wrong:drie@voorbeeld.nl"); n != 3 {
		t.Fatalf("counted %d, want 3", n)
	}
}

// A code sign-in leaves an open sign-up of a new address alone: its code is
// in the inbox already.
func TestACodeSignInKeepsAnOpenSignup(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	password, _ := HashNewPassword("long enough pw")
	ticket, err := s.StartSignup(t.Context(), SignupStart{Email: "nieuw@voorbeeld.nl", Password: password, Lang: i18n.NL, Network: ownNet}, testSite, now)
	if err != nil {
		t.Fatal(err)
	}
	code := newestCode(t, s, "nieuw@voorbeeld.nl")
	if err := s.StartCodeSignIn(t.Context(), CodeStart{Email: "nieuw@voorbeeld.nl", Lang: i18n.NL, Network: strangerNet}, now.Add(time.Second)); err != nil {
		t.Fatalf("a stranger's code sign-in: %v", err)
	}
	if newestCode(t, s, "nieuw@voorbeeld.nl") != code {
		t.Fatal("a code email went out")
	}
	if _, err := s.VerifySignupCode(t.Context(), ticket, code, ownNet, nextSession(1, now), now.Add(2*time.Second)); err != nil {
		t.Fatalf("the owner's sign-up after it: %v", err)
	}
}

// Without an app key no network is known, and none is noted.
func TestNoAppKeyKnowsNoNetwork(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	keys := s.Keys
	s.Keys = nil
	t.Cleanup(func() { s.Keys = keys })
	if err := s.KnownNetwork(t.Context(), "geen@voorbeeld.nl", ownNet, now); err != nil {
		t.Fatal(err)
	}
	if n := rowsIn(t, s, "code_limits", "key LIKE 'ok:%'"); n != 0 {
		t.Fatalf("%d known networks noted without a key", n)
	}
}
