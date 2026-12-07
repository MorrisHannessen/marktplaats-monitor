// Package secrets seals the credentials the app receives and must use again,
// such as the Telegram bot token, with one app key. A copy of the database then
// shows no credentials. Secrets the app hands out and only compares, such as
// session tokens, are hashed instead and never come here. Short ones, the
// six-digit codes, are the exception (#113): a plain hash of a million
// possible codes is undone at once, so they get a MAC with a key derived from
// the app key (MAC), which a copy of the database doesn't have.
//
// A sealed value is AES-256-GCM with a random nonce, laid out as one version
// byte, the key ID, the nonce, then the ciphertext and tag. The key ID says which
// key opens the value, so changing keys needs no numbering. Each value is tied to
// where it lives, so one copied into another column or account doesn't open.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
)

const (
	formatVersion = 0x01
	keySize       = 32
	keyIDSize     = 4
	nonceSize     = 12
	// The version byte, the key ID, the nonce and the GCM tag.
	minSealedSize = 1 + keyIDSize + nonceSize + 16
	// Part of what each value is tied to; a new format gets a new label.
	label = "mm-secret-v1"

	// EnvKey holds the key that seals and opens values. EnvPreviousKey is only
	// set while changing keys: it opens old values and never seals new ones.
	EnvKey         = "APP_ENCRYPTION_KEY"
	EnvPreviousKey = "APP_ENCRYPTION_KEY_PREVIOUS"
	// EnvScraperKey holds the scrapers' key (#137). It seals only their copy of
	// the OpenAI key, so a scraper needs no app key. It has no previous key: the
	// app writes the copy again at every start.
	EnvScraperKey = "SCRAPER_ENCRYPTION_KEY"
)

var (
	// ErrNoKey means the app key isn't set.
	ErrNoKey = errors.New("set " + EnvKey + " to 32 random bytes in base64 (openssl rand -base64 32); the app seals the Telegram token and the AI key with it")
	// ErrUnknownKey means no key this app has opens the value: it was sealed with
	// another one.
	ErrUnknownKey = errors.New("sealed with an unknown key")
	// ErrSealBroken means the value was changed, or belongs somewhere else.
	ErrSealBroken = errors.New("sealed value is broken")
)

// Keys seals and opens values. A nil *Keys has no key: Seal and Open return
// ErrNoKey.
type Keys struct {
	current  *key
	previous *key // nil when no key is being changed.
}

type key struct {
	id   string
	aead cipher.AEAD
	// mac keys MAC: derived from the raw key, never the key itself.
	mac []byte
}

func newKey(raw []byte) (*key, error) {
	if len(raw) != keySize {
		return nil, fmt.Errorf("a key must be %d bytes, not %d", keySize, len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	derive := hmac.New(sha256.New, raw)
	derive.Write([]byte(label + ":mac"))
	return &key{hex.EncodeToString(sum[:keyIDSize]), aead, derive.Sum(nil)}, nil
}

// MAC returns HMAC-SHA256 of data under purpose: first with the current key,
// then with the previous one while keys change. Store the first; a value
// matches when it equals any (MACMatches). A nil *Keys returns ErrNoKey.
func (k *Keys) MAC(purpose string, data []byte) ([][]byte, error) {
	if k == nil || k.current == nil {
		return nil, ErrNoKey
	}
	keys := []*key{k.current}
	if k.previous != nil {
		keys = append(keys, k.previous)
	}
	out := make([][]byte, 0, len(keys))
	for _, key := range keys {
		m := hmac.New(sha256.New, key.mac)
		m.Write([]byte(purpose))
		m.Write([]byte{0})
		m.Write(data)
		out = append(out, m.Sum(nil))
	}
	return out, nil
}

// MACMatches reports whether stored is one of macs, in constant time for each.
func MACMatches(macs [][]byte, stored []byte) bool {
	match := false
	for _, m := range macs {
		if hmac.Equal(m, stored) {
			match = true
		}
	}
	return match
}

// New returns Keys that seal with current and also open what previous sealed,
// when it's given.
func New(current, previous []byte) (*Keys, error) {
	c, err := newKey(current)
	if err != nil {
		return nil, err
	}
	k := &Keys{current: c}
	if previous != nil {
		if k.previous, err = newKey(previous); err != nil {
			return nil, err
		}
	}
	return k, nil
}

// FromEnv reads the keys from the environment. It returns ErrNoKey when the app
// key isn't set, and says which setting is wrong otherwise, never its value.
func FromEnv() (*Keys, error) {
	value := os.Getenv(EnvKey)
	if value == "" {
		return nil, ErrNoKey
	}
	current, err := decode(EnvKey, value)
	if err != nil {
		return nil, err
	}
	var previous []byte
	if value := os.Getenv(EnvPreviousKey); value != "" {
		if previous, err = decode(EnvPreviousKey, value); err != nil {
			return nil, err
		}
	}
	return New(current, previous)
}

// ScraperFromEnv reads the scrapers' key from the environment. It returns
// ErrNoKey when it isn't set.
func ScraperFromEnv() (*Keys, error) {
	value := os.Getenv(EnvScraperKey)
	if value == "" {
		return nil, ErrNoKey
	}
	raw, err := decode(EnvScraperKey, value)
	if err != nil {
		return nil, err
	}
	return New(raw, nil)
}

// Shares says whether k and other have a key in common, by ID.
func (k *Keys) Shares(other *Keys) bool {
	if k == nil || other == nil {
		return false
	}
	ours := []string{k.CurrentID(), k.PreviousID()}
	for _, id := range []string{other.CurrentID(), other.PreviousID()} {
		for _, own := range ours {
			if id != "" && id == own {
				return true
			}
		}
	}
	return false
}

func decode(name, value string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != keySize {
		return nil, errors.New("set " + name + " to 32 random bytes in base64 (openssl rand -base64 32)")
	}
	return raw, nil
}

// CurrentID is the ID of the key that seals new values.
func (k *Keys) CurrentID() string {
	if k == nil {
		return ""
	}
	return k.current.id
}

// PreviousID is the ID of the key that only opens old values, "" when no key is
// being changed.
func (k *Keys) PreviousID() string {
	if k == nil || k.previous == nil {
		return ""
	}
	return k.previous.id
}

// additional is what a value is tied to: where it lives, such as
// "telegram_credentials.bot_token" or "user_totp.secret:<user id>".
func additional(place string) []byte {
	return []byte(label + "\x00" + place)
}

// Seal encrypts plain for place, with a new nonce each time.
func (k *Keys) Seal(place string, plain []byte) ([]byte, error) {
	if k == nil {
		return nil, ErrNoKey
	}
	id, err := hex.DecodeString(k.current.id)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 0, minSealedSize+len(plain))
	head = append(append(head, formatVersion), id...)
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	head = append(head, nonce...)
	return k.current.aead.Seal(head, nonce, plain, additional(place)), nil
}

// KeyID returns the ID of the key that sealed a value, or "" when it isn't in
// this format, like a value from before this package.
func KeyID(sealed []byte) string {
	if len(sealed) < minSealedSize || sealed[0] != formatVersion {
		return ""
	}
	return hex.EncodeToString(sealed[1 : 1+keyIDSize])
}

// Open decrypts what Seal made for the same place.
func (k *Keys) Open(place string, sealed []byte) ([]byte, error) {
	if k == nil {
		return nil, ErrNoKey
	}
	var opener *key
	switch id := KeyID(sealed); {
	case id == "":
		return nil, ErrUnknownKey
	case id == k.current.id:
		opener = k.current
	case k.previous != nil && id == k.previous.id:
		opener = k.previous
	default:
		return nil, ErrUnknownKey
	}
	nonce := sealed[1+keyIDSize : 1+keyIDSize+nonceSize]
	plain, err := opener.aead.Open(nil, nonce, sealed[1+keyIDSize+nonceSize:], additional(place))
	if err != nil {
		return nil, ErrSealBroken
	}
	return plain, nil
}
