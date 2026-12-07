package secrets

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

var (
	keyA = bytes.Repeat([]byte("a"), keySize)
	keyB = bytes.Repeat([]byte("b"), keySize)
)

func mustKeys(t *testing.T, current, previous []byte) *Keys {
	t.Helper()
	k, err := New(current, previous)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealThenOpenGivesTheValueBack(t *testing.T) {
	k := mustKeys(t, keyA, nil)
	first, err := k.Seal("telegram_credentials.bot_token", []byte("123:SECRET"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := k.Seal("telegram_credentials.bot_token", []byte("123:SECRET"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("two seals of one value should differ")
	}
	if bytes.Contains(first, []byte("123:SECRET")) {
		t.Fatal("the sealed value shows the plain text")
	}
	plain, err := k.Open("telegram_credentials.bot_token", first)
	if err != nil || string(plain) != "123:SECRET" {
		t.Fatalf("Open = %q, %v", plain, err)
	}
	if KeyID(first) != k.CurrentID() {
		t.Fatalf("KeyID = %q, want %q", KeyID(first), k.CurrentID())
	}
}

func TestAValueOnlyOpensWhereItWasSealed(t *testing.T) {
	k := mustKeys(t, keyA, nil)
	sealed, err := k.Seal("user_totp.secret:1", []byte("value"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Open("user_totp.secret:2", sealed); !errors.Is(err, ErrSealBroken) {
		t.Fatalf("another place: %v, want ErrSealBroken", err)
	}
	// Each part of the value counts: the nonce, the ciphertext and the tag.
	for _, at := range []int{1 + keyIDSize, 1 + keyIDSize + nonceSize, len(sealed) - 1} {
		changed := bytes.Clone(sealed)
		changed[at] ^= 1
		if _, err := k.Open("user_totp.secret:1", changed); !errors.Is(err, ErrSealBroken) {
			t.Fatalf("byte %d changed: %v, want ErrSealBroken", at, err)
		}
	}
}

func TestKeyIDPicksTheKeyThatOpens(t *testing.T) {
	old := mustKeys(t, keyB, nil)
	sealed, err := old.Seal("place", []byte("value"))
	if err != nil {
		t.Fatal(err)
	}
	both := mustKeys(t, keyA, keyB)
	plain, err := both.Open("place", sealed)
	if err != nil || string(plain) != "value" {
		t.Fatalf("Open with the previous key = %q, %v", plain, err)
	}
	if both.PreviousID() != old.CurrentID() || old.PreviousID() != "" {
		t.Fatalf("PreviousID = %q and %q", both.PreviousID(), old.PreviousID())
	}
	// The previous key opens old values and never seals new ones.
	fresh, err := both.Seal("place", []byte("value"))
	if err != nil {
		t.Fatal(err)
	}
	if KeyID(fresh) != both.CurrentID() || both.CurrentID() == old.CurrentID() {
		t.Fatalf("sealed with %q, want the current key %q", KeyID(fresh), both.CurrentID())
	}
	if _, err := mustKeys(t, keyA, nil).Open("place", sealed); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("without the key: %v, want ErrUnknownKey", err)
	}
}

func TestOpenRefusesWhatIsNotInThisFormat(t *testing.T) {
	k := mustKeys(t, keyA, nil)
	sealed, err := k.Seal("place", []byte("value"))
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Clone(sealed)
	other[0] = 0x02
	for name, value := range map[string][]byte{"empty": nil, "short": sealed[:10], "another version": other} {
		if _, err := k.Open("place", value); !errors.Is(err, ErrUnknownKey) {
			t.Errorf("%s: %v, want ErrUnknownKey", name, err)
		}
		if KeyID(value) != "" {
			t.Errorf("%s: KeyID = %q", name, KeyID(value))
		}
	}
}

func TestNilKeysSayTheKeyIsMissing(t *testing.T) {
	var k *Keys
	if _, err := k.Seal("place", []byte("value")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := k.Open("place", []byte("value")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Open: %v", err)
	}
}

func TestFromEnv(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(keyA)
	short := base64.StdEncoding.EncodeToString(keyA[:31])
	cases := []struct {
		name, current, previous string
		wantErr                 string
	}{
		{"missing", "", "", "set APP_ENCRYPTION_KEY to 32 random bytes"},
		{"not base64", "not base64!", "", "set APP_ENCRYPTION_KEY to 32 random bytes"},
		{"too short", short, "", "set APP_ENCRYPTION_KEY to 32 random bytes"},
		{"bad previous", encoded, short, "set APP_ENCRYPTION_KEY_PREVIOUS to 32 random bytes"},
		{"fine", encoded, "", ""},
		{"fine with previous", encoded, base64.StdEncoding.EncodeToString(keyB), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvKey, c.current)
			t.Setenv(EnvPreviousKey, c.previous)
			k, err := FromEnv()
			if c.wantErr == "" {
				if err != nil || k == nil {
					t.Fatalf("FromEnv = %v, %v", k, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("FromEnv error = %v, want %q", err, c.wantErr)
			}
			for _, secret := range []string{c.current, c.previous} {
				if secret != "" && strings.Contains(err.Error(), secret) {
					t.Fatal("the error shows the key's value")
				}
			}
		})
	}
	t.Setenv(EnvKey, "")
	t.Setenv(EnvPreviousKey, "")
	if _, err := FromEnv(); !errors.Is(err, ErrNoKey) {
		t.Fatalf("missing key: %v, want ErrNoKey", err)
	}
}

// The scrapers' key must not be one of the app's keys (#137).
func TestShares(t *testing.T) {
	keyC := bytes.Repeat([]byte("c"), keySize)
	mustNew := func(current, previous []byte) *Keys {
		t.Helper()
		k, err := New(current, previous)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	app := mustNew(keyA, keyB)
	for name, tc := range map[string]struct {
		other *Keys
		want  bool
	}{
		"the current key":  {mustNew(keyA, nil), true},
		"the previous key": {mustNew(keyB, nil), true},
		"another key":      {mustNew(keyC, nil), false},
		"no key":           {nil, false},
	} {
		if got := tc.other.Shares(app); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestScraperFromEnv(t *testing.T) {
	t.Setenv(EnvScraperKey, "")
	if _, err := ScraperFromEnv(); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	t.Setenv(EnvScraperKey, "c2hvcnQ=")
	if _, err := ScraperFromEnv(); err == nil || !strings.Contains(err.Error(), "set "+EnvScraperKey) || strings.Contains(err.Error(), "c2hvcnQ") {
		t.Fatal(err)
	}
	t.Setenv(EnvScraperKey, base64.StdEncoding.EncodeToString(keyA))
	if k, err := ScraperFromEnv(); err != nil || k.PreviousID() != "" {
		t.Fatal(err)
	}
}

// A MAC depends on the key and the purpose, and on nothing else: the codes
// ("code", #113) and the known networks ("known-network", #109) never share
// one. While keys change, the previous key's MAC comes second.
func TestMACIsPerKeyAndPurpose(t *testing.T) {
	a := mustKeys(t, keyA, nil)
	one, err := a.MAC("known-network", []byte("x"))
	if err != nil || len(one) != 1 || len(one[0]) != 32 {
		t.Fatalf("%x %v", one, err)
	}
	both, _ := mustKeys(t, keyA, keyB).MAC("known-network", []byte("x"))
	code, _ := a.MAC("code", []byte("x"))
	rotated, _ := mustKeys(t, keyB, keyA).MAC("known-network", []byte("x"))
	if len(both) != 2 || !bytes.Equal(one[0], both[0]) || bytes.Equal(one[0], code[0]) {
		t.Fatal("a MAC that doesn't follow its key and purpose")
	}
	if bytes.Equal(one[0], rotated[0]) || !MACMatches(rotated, one[0]) {
		t.Fatal("after a key change the old MAC must match only through the previous key")
	}
	if _, err := (*Keys)(nil).MAC("known-network", nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
}
