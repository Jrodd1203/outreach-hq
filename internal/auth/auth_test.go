package auth_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

// fixture is a migrated database with one user, plus a way to build services
// that share the database but disagree about what time it is.
type fixture struct {
	pool *pgxpool.Pool
	user dbgen.User
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	pool := dbtest.NewPool(t)
	user, err := dbgen.New(pool).CreateUser(context.Background(), dbgen.CreateUserParams{
		OidcIssuer:  "https://issuer.example",
		OidcSubject: "subject-1",
		Email:       "lead@example.org",
		DisplayName: "Sample Lead",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return fixture{pool: pool, user: user}
}

// service returns a Service whose clock reads now+offset.
func (f fixture) service(offset time.Duration) *auth.Service {
	return auth.NewService(dbgen.New(f.pool), auth.Options{
		Now: func() time.Time { return time.Now().Add(offset) },
	})
}

func (f fixture) sessionCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	return n
}

func TestSessionRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service(0)

	session, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	if got := time.Until(session.ExpiresAt); got < auth.SessionLifetime-time.Minute || got > auth.SessionLifetime+time.Minute {
		t.Errorf("session expires in %v, want about %v", got, auth.SessionLifetime)
	}

	identity, err := svc.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if identity.UserID != f.user.ID {
		t.Errorf("Authenticate() user = %s, want %s", identity.UserID, f.user.ID)
	}
	if identity.SessionID == uuid.Nil {
		t.Error("Authenticate() returned a nil session ID")
	}

	t.Run("starting a session records the login time", func(t *testing.T) {
		user, err := dbgen.New(f.pool).GetUser(ctx, f.user.ID)
		if err != nil {
			t.Fatalf("GetUser() error = %v", err)
		}
		if user.LastLoginAt == nil {
			t.Error("last_login_at is still NULL after StartSession")
		}
	})
}

func TestTokensAreUnpredictableAndStoredOnlyAsHashes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service(0)

	first, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	second, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	if first.Token == second.Token {
		t.Fatal("two sessions were given the same token")
	}
	// 32 random bytes, base64url without padding.
	if len(first.Token) != 43 {
		t.Errorf("token length = %d, want 43", len(first.Token))
	}

	rows, err := f.pool.Query(ctx, `SELECT token_hash FROM sessions`)
	if err != nil {
		t.Fatalf("read sessions: %v", err)
	}
	defer rows.Close()

	want := sha256.Sum256([]byte(first.Token))
	foundHash := false
	for rows.Next() {
		var stored []byte
		if err := rows.Scan(&stored); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if strings.Contains(string(stored), first.Token) || strings.Contains(string(stored), second.Token) {
			t.Error("a raw session token is stored in the database")
		}
		if string(stored) == string(want[:]) {
			foundHash = true
		}
	}
	if !foundHash {
		t.Error("the SHA-256 of the token was not found in the database")
	}
}

func TestAuthenticateRejects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service(0)

	live, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}

	// A token of the right shape that was never issued: flip the last character.
	last := live.Token[len(live.Token)-1]
	replacement := byte('A')
	if last == 'A' {
		replacement = 'B'
	}
	neverIssued := live.Token[:len(live.Token)-1] + string(replacement)

	tests := []struct {
		name  string
		token string
	}{
		{"empty token", ""},
		{"short token", "abc"},
		{"right length, never issued", neverIssued},
		{"token with padding appended", live.Token + "="},
		{"very long token", strings.Repeat("a", 10_000)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := svc.Authenticate(ctx, tt.token); !errors.Is(err, auth.ErrUnauthenticated) {
				t.Errorf("Authenticate() error = %v, want ErrUnauthenticated", err)
			}
		})
	}

	if _, err := svc.Authenticate(ctx, live.Token); err != nil {
		t.Errorf("the genuine token stopped working: %v", err)
	}
}

func TestSessionExpiresAfterItsLifetime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)

	// A session started longer ago than the lifetime is already expired.
	longAgo := f.service(-(auth.SessionLifetime + time.Hour))
	session, err := longAgo.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}

	if _, err := f.service(0).Authenticate(ctx, session.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("Authenticate() error = %v, want ErrUnauthenticated for an expired session", err)
	}
}

func TestIdleSessionIsEndedAndRemoved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)

	session, err := f.service(0).StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}

	t.Run("still valid just inside the idle timeout", func(t *testing.T) {
		almost := f.service(auth.SessionIdleTimeout - time.Hour)
		if _, err := almost.Authenticate(ctx, session.Token); err != nil {
			t.Fatalf("Authenticate() error = %v, want the session to be live", err)
		}
	})

	// The check above touched the session, so idleness is measured from now.
	t.Run("rejected and deleted once idle too long", func(t *testing.T) {
		later := f.service(auth.SessionIdleTimeout + time.Hour)
		if _, err := later.Authenticate(ctx, session.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Fatalf("Authenticate() error = %v, want ErrUnauthenticated", err)
		}
		if n := f.sessionCount(t); n != 0 {
			t.Errorf("%d sessions remain, want the idle session deleted", n)
		}
	})

	t.Run("stays rejected even when the clock goes back", func(t *testing.T) {
		if _, err := f.service(0).Authenticate(ctx, session.Token); !errors.Is(err, auth.ErrUnauthenticated) {
			t.Errorf("Authenticate() error = %v, want ErrUnauthenticated", err)
		}
	})
}

func TestUsingASessionKeepsItAlive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)

	session, err := f.service(0).StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE sessions SET last_seen_at = now() - interval '6 days'`); err != nil {
		t.Fatalf("backdate session: %v", err)
	}

	if _, err := f.service(0).Authenticate(ctx, session.Token); err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}

	var lastSeen time.Time
	if err := f.pool.QueryRow(ctx, `SELECT last_seen_at FROM sessions`).Scan(&lastSeen); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if age := time.Since(lastSeen); age > time.Minute {
		t.Errorf("last_seen_at is %v old after use, want it refreshed", age)
	}
}

func TestEndSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	svc := f.service(0)

	laptop, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}
	phone, err := svc.StartSession(ctx, f.user.ID)
	if err != nil {
		t.Fatalf("StartSession() error = %v", err)
	}

	if err := svc.EndSession(ctx, laptop.Token); err != nil {
		t.Fatalf("EndSession() error = %v", err)
	}
	if _, err := svc.Authenticate(ctx, laptop.Token); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Errorf("ended session still authenticates: error = %v", err)
	}
	if _, err := svc.Authenticate(ctx, phone.Token); err != nil {
		t.Errorf("ending one session ended another: %v", err)
	}

	t.Run("ending it again, or ending nonsense, is harmless", func(t *testing.T) {
		for _, token := range []string{laptop.Token, "", "not-a-token"} {
			if err := svc.EndSession(ctx, token); err != nil {
				t.Errorf("EndSession(%q) error = %v, want nil", token, err)
			}
		}
	})
}
