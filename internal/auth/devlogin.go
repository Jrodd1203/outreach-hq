package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// DevIssuer is the identity issuer recorded for users created by DevLogin. It
// is not a URL, so it can never collide with a real OpenID Connect issuer.
const DevIssuer = "dev-login"

var (
	// ErrDevLoginDisabled is returned by DevLogin outside development.
	ErrDevLoginDisabled = errors.New("dev login is disabled")
	// ErrInvalidEmail is returned when an address is not a plain email address.
	ErrInvalidEmail = errors.New("invalid email address")
)

// DevLogin signs in as the user with the given email, creating the user on
// first use. There is no password and no proof of identity: it exists so the
// app can be run locally without an identity provider, and it refuses to work
// unless the Service was created with AllowDevLogin.
func (s *Service) DevLogin(ctx context.Context, email, displayName string) (Session, error) {
	if !s.allowDevLogin {
		return Session{}, ErrDevLoginDisabled
	}

	email, err := normalizeEmail(email)
	if err != nil {
		return Session{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}

	user, err := s.q.GetUserByIdentity(ctx, dbgen.GetUserByIdentityParams{
		OidcIssuer:  DevIssuer,
		OidcSubject: email,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		user, err = s.q.CreateUser(ctx, dbgen.CreateUserParams{
			OidcIssuer:  DevIssuer,
			OidcSubject: email,
			Email:       email,
			DisplayName: displayName,
		})
	}
	if err != nil {
		return Session{}, fmt.Errorf("find or create dev user: %w", err)
	}

	return s.StartSession(ctx, user.ID)
}

// normalizeEmail lowercases and trims an address and rejects anything that is
// not a bare address, such as "Name <a@b.c>" or a list.
func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email || parsed.Name != "" {
		return "", ErrInvalidEmail
	}
	return email, nil
}
