package db_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

// These tests run the generated queries against a real database. They exist
// to catch a query whose SQL is valid but whose behavior is wrong, and to
// prove the configured Go types (uuid.UUID, time.Time) round-trip through pgx.

func createTestUser(t *testing.T, q *dbgen.Queries, subject string) dbgen.User {
	t.Helper()
	user, err := q.CreateUser(context.Background(), dbgen.CreateUserParams{
		OidcIssuer:  "https://issuer.example",
		OidcSubject: subject,
		Email:       subject + "@example.org",
		DisplayName: "User " + subject,
	})
	if err != nil {
		t.Fatalf("CreateUser(%s) error = %v", subject, err)
	}
	return user
}

func TestUserQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := dbgen.New(openMigrated(t))

	created := createTestUser(t, q, "alpha")
	if created.ID == uuid.Nil {
		t.Fatal("CreateUser returned a nil ID")
	}
	if created.CreatedAt.IsZero() {
		t.Error("CreateUser returned a zero created_at")
	}
	if created.LastLoginAt != nil {
		t.Errorf("new user has last_login_at = %v, want nil", created.LastLoginAt)
	}

	byID, err := q.GetUser(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if byID != created {
		t.Errorf("GetUser() = %+v, want %+v", byID, created)
	}

	byIdentity, err := q.GetUserByIdentity(ctx, dbgen.GetUserByIdentityParams{
		OidcIssuer:  "https://issuer.example",
		OidcSubject: "alpha",
	})
	if err != nil {
		t.Fatalf("GetUserByIdentity() error = %v", err)
	}
	if byIdentity.ID != created.ID {
		t.Errorf("GetUserByIdentity() found %s, want %s", byIdentity.ID, created.ID)
	}

	t.Run("unknown ID is not found", func(t *testing.T) {
		if _, err := q.GetUser(ctx, uuid.New()); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetUser(unknown) error = %v, want pgx.ErrNoRows", err)
		}
	})
	t.Run("same subject under another issuer is not found", func(t *testing.T) {
		_, err := q.GetUserByIdentity(ctx, dbgen.GetUserByIdentityParams{
			OidcIssuer:  "https://other-issuer.example",
			OidcSubject: "alpha",
		})
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetUserByIdentity(other issuer) error = %v, want pgx.ErrNoRows", err)
		}
	})
}

func TestSessionQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)
	q := dbgen.New(pool)
	user := createTestUser(t, q, "alpha")

	liveHash := []byte("hash-of-a-live-token")
	live, err := q.CreateSession(ctx, dbgen.CreateSessionParams{
		TokenHash: liveHash,
		UserID:    user.ID,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateSession(live) error = %v", err)
	}

	expiredHash := []byte("hash-of-an-expired-token")
	if _, err := q.CreateSession(ctx, dbgen.CreateSessionParams{
		TokenHash: expiredHash,
		UserID:    user.ID,
		ExpiresAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("CreateSession(expired) error = %v", err)
	}

	t.Run("live session is found by token hash", func(t *testing.T) {
		got, err := q.GetSessionByTokenHash(ctx, liveHash)
		if err != nil {
			t.Fatalf("GetSessionByTokenHash() error = %v", err)
		}
		if got.ID != live.ID || got.UserID != user.ID || !bytes.Equal(got.TokenHash, liveHash) {
			t.Errorf("GetSessionByTokenHash() = %+v, want session %s for user %s", got, live.ID, user.ID)
		}
	})
	t.Run("expired session is not returned", func(t *testing.T) {
		if _, err := q.GetSessionByTokenHash(ctx, expiredHash); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetSessionByTokenHash(expired) error = %v, want pgx.ErrNoRows", err)
		}
	})
	t.Run("unknown token hash is not found", func(t *testing.T) {
		if _, err := q.GetSessionByTokenHash(ctx, []byte("no-such-hash")); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetSessionByTokenHash(unknown) error = %v, want pgx.ErrNoRows", err)
		}
	})
	t.Run("touch moves last_seen_at forward", func(t *testing.T) {
		// Backdate the row so the change is visible regardless of clock resolution.
		if _, err := pool.Exec(ctx,
			`UPDATE sessions SET last_seen_at = now() - interval '1 hour' WHERE id = $1`, live.ID); err != nil {
			t.Fatalf("backdate session: %v", err)
		}
		if err := q.TouchSession(ctx, live.ID); err != nil {
			t.Fatalf("TouchSession() error = %v", err)
		}
		got, err := q.GetSessionByTokenHash(ctx, liveHash)
		if err != nil {
			t.Fatalf("GetSessionByTokenHash() error = %v", err)
		}
		if time.Since(got.LastSeenAt) > time.Minute {
			t.Errorf("last_seen_at = %v, want about now", got.LastSeenAt)
		}
	})
	t.Run("cleanup removes only expired sessions", func(t *testing.T) {
		removed, err := q.DeleteExpiredSessions(ctx)
		if err != nil {
			t.Fatalf("DeleteExpiredSessions() error = %v", err)
		}
		if removed != 1 {
			t.Errorf("DeleteExpiredSessions() removed %d, want 1", removed)
		}
		if _, err := q.GetSessionByTokenHash(ctx, liveHash); err != nil {
			t.Errorf("live session was removed by cleanup: %v", err)
		}
	})
	t.Run("delete by token hash signs out one session", func(t *testing.T) {
		if err := q.DeleteSessionByTokenHash(ctx, liveHash); err != nil {
			t.Fatalf("DeleteSessionByTokenHash() error = %v", err)
		}
		if _, err := q.GetSessionByTokenHash(ctx, liveHash); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("session still present after delete: error = %v", err)
		}
	})
}

func TestDeleteUserSessionsOnlyAffectsThatUser(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q := dbgen.New(openMigrated(t))
	alpha := createTestUser(t, q, "alpha")
	beta := createTestUser(t, q, "beta")

	newSession := func(user dbgen.User, hash string) {
		t.Helper()
		if _, err := q.CreateSession(ctx, dbgen.CreateSessionParams{
			TokenHash: []byte(hash),
			UserID:    user.ID,
			ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatalf("CreateSession(%s) error = %v", hash, err)
		}
	}
	newSession(alpha, "alpha-laptop")
	newSession(alpha, "alpha-phone")
	newSession(beta, "beta-laptop")

	removed, err := q.DeleteUserSessions(ctx, alpha.ID)
	if err != nil {
		t.Fatalf("DeleteUserSessions() error = %v", err)
	}
	if removed != 2 {
		t.Errorf("DeleteUserSessions() removed %d, want 2", removed)
	}
	if _, err := q.GetSessionByTokenHash(ctx, []byte("beta-laptop")); err != nil {
		t.Errorf("another user's session was removed: %v", err)
	}
}
