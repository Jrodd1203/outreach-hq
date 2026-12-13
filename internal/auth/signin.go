package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

// ErrIncompleteIdentity means the identity provider did not say who the
// person is: the issuer or subject is missing.
var ErrIncompleteIdentity = errors.New("identity has no issuer or subject")

// ExternalIdentity is what an identity provider asserts about a person who
// has just authenticated with it. The caller must have verified the assertion
// (signature, audience, expiry, nonce) before building one of these.
type ExternalIdentity struct {
	// Issuer and Subject together identify the person, permanently.
	Issuer  string
	Subject string
	// Email is how to reach the person. It is not their identity: it can
	// change, and it is only as trustworthy as EmailVerified says.
	Email         string
	EmailVerified bool
	// DisplayName may be empty, in which case one is derived from the email.
	DisplayName string
}

// SignIn starts a session for the person an identity provider has
// authenticated, creating their user on first sign-in and refreshing their
// email, name, and verification status on later ones.
//
// Signing in grants nothing by itself. A new user belongs to no organization
// and no campaign until they accept an invitation.
func (s *Service) SignIn(ctx context.Context, identity ExternalIdentity) (Session, error) {
	if identity.Issuer == "" || identity.Subject == "" {
		return Session{}, ErrIncompleteIdentity
	}
	email, err := mail.NormalizeAddress(identity.Email)
	if err != nil {
		return Session{}, ErrInvalidEmail
	}
	displayName := strings.TrimSpace(identity.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}

	user, err := s.q.UpsertUserOnSignIn(ctx, dbgen.UpsertUserOnSignInParams{
		OidcIssuer:    identity.Issuer,
		OidcSubject:   identity.Subject,
		Email:         email,
		DisplayName:   displayName,
		EmailVerified: identity.EmailVerified,
	})
	if err != nil {
		return Session{}, fmt.Errorf("record sign-in: %w", err)
	}
	return s.StartSession(ctx, user.ID)
}
