// Package mail holds what the application knows about email that does not
// depend on any provider. Provider integrations live in its subpackages.
package mail

import (
	"errors"
	netmail "net/mail"
	"strings"
)

// ErrInvalidAddress is returned for anything that is not one bare email address.
var ErrInvalidAddress = errors.New("invalid email address")

// NormalizeAddress returns the form of an address used everywhere in the
// application: trimmed and lowercased. Addresses are compared and stored in
// this form, and the database rejects any other.
//
// It rejects input that is not a single bare address, such as
// "Name <a@example.org>" or a comma-separated list.
func NormalizeAddress(raw string) (string, error) {
	address := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := netmail.ParseAddress(address)
	if err != nil || parsed.Address != address || parsed.Name != "" {
		return "", ErrInvalidAddress
	}
	return address, nil
}
