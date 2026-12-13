package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func TestDevLoginIsRefusedUnlessEnabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)

	// The zero Options are what production uses.
	svc := auth.NewService(dbgen.New(pool), auth.Options{})
	if _, err := svc.DevLogin(ctx, "lead@example.org", ""); !errors.Is(err, auth.ErrDevLoginDisabled) {
		t.Fatalf("DevLogin() error = %v, want ErrDevLoginDisabled", err)
	}

	var users int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 0 {
		t.Errorf("a refused dev login created %d users", users)
	}
}

func TestDevLoginCreatesTheUserOnceAndSignsIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{AllowDevLogin: true})

	first, err := svc.DevLogin(ctx, "  Lead@Example.org ", "Sample Lead")
	if err != nil {
		t.Fatalf("DevLogin() error = %v", err)
	}
	firstIdentity, err := svc.Authenticate(ctx, first.Token)
	if err != nil {
		t.Fatalf("the dev login session does not authenticate: %v", err)
	}

	// Same person, written differently, and a different display name.
	second, err := svc.DevLogin(ctx, "lead@example.org", "Someone Else")
	if err != nil {
		t.Fatalf("second DevLogin() error = %v", err)
	}
	secondIdentity, err := svc.Authenticate(ctx, second.Token)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if firstIdentity.UserID != secondIdentity.UserID {
		t.Errorf("the same email signed in as two users: %s and %s", firstIdentity.UserID, secondIdentity.UserID)
	}

	user, err := dbgen.New(pool).GetUser(ctx, firstIdentity.UserID)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if user.Email != "lead@example.org" {
		t.Errorf("email = %q, want it lowercased and trimmed", user.Email)
	}
	if user.OidcIssuer != auth.DevIssuer || user.OidcSubject != "lead@example.org" {
		t.Errorf("identity = (%q, %q), want (%q, the email)", user.OidcIssuer, user.OidcSubject, auth.DevIssuer)
	}
	if user.DisplayName != "Sample Lead" {
		t.Errorf("display name = %q, want the name from the first login kept", user.DisplayName)
	}
}

func TestDevLoginDefaultsTheDisplayName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{AllowDevLogin: true})

	session, err := svc.DevLogin(ctx, "chair@example.org", "   ")
	if err != nil {
		t.Fatalf("DevLogin() error = %v", err)
	}
	identity, err := svc.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	profile, err := svc.Profile(ctx, identity.UserID)
	if err != nil {
		t.Fatalf("Profile() error = %v", err)
	}
	if profile.DisplayName != "chair" {
		t.Errorf("display name = %q, want the part of the email before the @", profile.DisplayName)
	}
}

func TestDevLoginRejectsInvalidEmail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{AllowDevLogin: true})

	for _, email := range []string{
		"",
		"   ",
		"not-an-email",
		"@example.org",
		"lead@",
		"Sample Lead <lead@example.org>",
		"a@example.org, b@example.org",
	} {
		if _, err := svc.DevLogin(ctx, email, ""); !errors.Is(err, auth.ErrInvalidEmail) {
			t.Errorf("DevLogin(%q) error = %v, want ErrInvalidEmail", email, err)
		}
	}

	var users int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 0 {
		t.Errorf("rejected logins created %d users", users)
	}
}
