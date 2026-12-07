package store

import (
	"crypto/sha256"
	"crypto/subtle"

	"marktplaats-monitor/internal/secrets"
)

// The six-digit codes (sign-up, code sign-in, proof it's you) are kept as a
// MAC with a key derived from the app key, salted with a random value of the
// row's own (#113). A plain hash of one of a million codes is undone at once
// by anyone with a copy of the database, such as a leaked backup; the MAC
// needs the key too. Codes rows hold no key ID: a change of keys checks the
// previous key as well (secrets.Keys.MAC).
const codePurpose = "code"

// codeHash is what is stored for code. code is normalised already.
func (s *Store) codeHash(salt []byte, code string) ([]byte, error) {
	macs, err := s.Keys.MAC(codePurpose, append(append([]byte{}, salt...), code...))
	if err != nil {
		return nil, err
	}
	return macs[0], nil
}

// codeMatches reports whether the typed code, normalised, is the one stored.
//
// TODO(#113): drop the plain SHA-256 in the release after this one. Until
// then a row the previous release wrote, a code sent in the hour before the
// deploy, still works. A MAC row can't match it: no code's plain hash equals a
// MAC.
func (s *Store) codeMatches(salt []byte, typed string, stored []byte) (bool, error) {
	data := append(append([]byte{}, salt...), typed...)
	macs, err := s.Keys.MAC(codePurpose, data)
	if err != nil {
		return false, err
	}
	legacy := sha256.Sum256(data)
	old := subtle.ConstantTimeCompare(legacy[:], stored) == 1
	return secrets.MACMatches(macs, stored) || old, nil
}
