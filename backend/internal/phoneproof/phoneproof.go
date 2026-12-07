// Package phoneproof holds the one-time codes and poll secrets shared by the
// flows that prove a phone number over WhatsApp (internal/signup,
// internal/passwordreset). Both are stored only as sha256.
package phoneproof

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
)

// NewCode returns a random 6-digit code.
func NewCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// NewSecret returns a random 256-bit secret, hex encoded.
func NewSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CodeHash binds the code to the number, so a code is only valid when sent
// from the number it was issued for.
func CodeHash(phone, code string) string { return HashHex(phone + ":" + code) }

// HashHex is the hex sha256 of s.
func HashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Equal compares two hashes in constant time.
func Equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
