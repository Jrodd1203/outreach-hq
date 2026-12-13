// Package token makes the random secrets that prove something to the server:
// session tokens and invitation tokens.
//
// A token is 256 random bits. Only its SHA-256 hash is ever stored, so a copy
// of the database cannot be used to sign in or accept an invitation. A plain
// hash is enough here because the input is random, not a guessable password.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const randomBytes = 32

// Length is the length of every token New returns.
var Length = base64.RawURLEncoding.EncodedLen(randomBytes)

// New returns a fresh token, safe to put in a cookie or a URL fragment.
// Never log it.
func New() (string, error) {
	raw := make([]byte, randomBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Hash returns what is stored for a token.
func Hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// WellFormed reports whether s has the shape of a token. Anything else cannot
// match a stored hash, so callers can reject it without a database lookup.
func WellFormed(s string) bool {
	return len(s) == Length
}
