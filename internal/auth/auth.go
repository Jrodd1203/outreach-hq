// Package auth decides who a request comes from: sessions, sign-in, and the
// signed-in user's profile. It knows nothing about HTTP or cookies.
package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/token"
)

const (
	// SessionLifetime is how long a session lasts no matter how it is used.
	SessionLifetime = 30 * 24 * time.Hour
	// SessionIdleTimeout ends a session that has not been used for this long.
	SessionIdleTimeout = 7 * 24 * time.Hour

	// touchInterval limits how often a session's last-seen time is written,
	// so an active user does not cause a database write on every request.
	touchInterval = 5 * time.Minute
)

// ErrUnauthenticated means the token does not identify a live session. It
// deliberately does not say why: unknown, expired, and idle look the same.
var ErrUnauthenticated = errors.New("unauthenticated")

// Identity is who a request comes from, established by Authenticate.
type Identity struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

// Session is a newly started session.
type Session struct {
	// Token is the secret the browser presents on later requests. It exists
	// only here and in the browser: the database stores its hash. Never log it.
	Token     string
	ExpiresAt time.Time
}

// Options configures a Service.
type Options struct {
	// AllowDevLogin enables DevLogin. It must be true only in development.
	AllowDevLogin bool
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time
}

// Service implements sessions and sign-in on top of the database.
type Service struct {
	q             *dbgen.Queries
	now           func() time.Time
	allowDevLogin bool
}

// NewService returns a Service that stores its state through q.
func NewService(q *dbgen.Queries, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{q: q, now: now, allowDevLogin: opts.AllowDevLogin}
}

// StartSession signs userID in and returns the new session's token.
func (s *Service) StartSession(ctx context.Context, userID uuid.UUID) (Session, error) {
	sessionToken, err := token.New()
	if err != nil {
		return Session{}, err
	}
	expiresAt := s.now().Add(SessionLifetime)

	if _, err := s.q.CreateSession(ctx, dbgen.CreateSessionParams{
		TokenHash: token.Hash(sessionToken),
		UserID:    userID,
		ExpiresAt: expiresAt,
	}); err != nil {
		return Session{}, fmt.Errorf("store session: %w", err)
	}
	if err := s.q.RecordUserLogin(ctx, userID); err != nil {
		return Session{}, fmt.Errorf("record login: %w", err)
	}
	return Session{Token: sessionToken, ExpiresAt: expiresAt}, nil
}

// Authenticate returns the identity behind sessionToken, or ErrUnauthenticated if
// the token is unknown, expired, or has been idle too long.
func (s *Service) Authenticate(ctx context.Context, sessionToken string) (Identity, error) {
	if !token.WellFormed(sessionToken) {
		return Identity{}, ErrUnauthenticated
	}

	session, err := s.q.GetSessionByTokenHash(ctx, token.Hash(sessionToken))
	if errors.Is(err, pgx.ErrNoRows) {
		return Identity{}, ErrUnauthenticated
	}
	if err != nil {
		return Identity{}, fmt.Errorf("look up session: %w", err)
	}

	idle := s.now().Sub(session.LastSeenAt)
	if idle > SessionIdleTimeout {
		if err := s.q.DeleteSessionByTokenHash(ctx, session.TokenHash); err != nil {
			return Identity{}, fmt.Errorf("remove idle session: %w", err)
		}
		return Identity{}, ErrUnauthenticated
	}
	if idle > touchInterval {
		if err := s.q.TouchSession(ctx, session.ID); err != nil {
			return Identity{}, fmt.Errorf("touch session: %w", err)
		}
	}

	return Identity{UserID: session.UserID, SessionID: session.ID}, nil
}

// EndSession signs out the session behind sessionToken. Ending a session that does
// not exist is not an error, so signing out twice is harmless.
func (s *Service) EndSession(ctx context.Context, sessionToken string) error {
	if !token.WellFormed(sessionToken) {
		return nil
	}
	if err := s.q.DeleteSessionByTokenHash(ctx, token.Hash(sessionToken)); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}
