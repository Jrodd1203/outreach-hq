package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func googleIdentity() auth.ExternalIdentity {
	return auth.ExternalIdentity{
		Issuer:        "https://accounts.example",
		Subject:       "1234567890",
		Email:         "Person@Example.org",
		EmailVerified: true,
		DisplayName:   "A. Person",
	}
}

func TestSignInCreatesTheUserOnFirstSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	// The zero Options are what production uses: no dev login.
	svc := auth.NewService(dbgen.New(pool), auth.Options{})

	session, err := svc.SignIn(ctx, googleIdentity())
	if err != nil {
		t.Fatalf("SignIn() error = %v", err)
	}
	identity, err := svc.Authenticate(ctx, session.Token)
	if err != nil {
		t.Fatalf("the sign-in session does not authenticate: %v", err)
	}

	user, err := dbgen.New(pool).GetUser(ctx, identity.UserID)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if user.OidcIssuer != "https://accounts.example" || user.OidcSubject != "1234567890" {
		t.Errorf("identity = (%q, %q), want what the provider asserted", user.OidcIssuer, user.OidcSubject)
	}
	if user.Email != "person@example.org" || !user.EmailVerified || user.DisplayName != "A. Person" {
		t.Errorf("user = %+v, want the normalized email, verified, with the given name", user)
	}
	if user.LastLoginAt == nil {
		t.Error("last_login_at was not recorded")
	}

	t.Run("signing in grants no memberships", func(t *testing.T) {
		profile, err := svc.Profile(ctx, identity.UserID)
		if err != nil {
			t.Fatalf("Profile() error = %v", err)
		}
		if profile.Organization != nil || len(profile.Campaigns) != 0 {
			t.Errorf("profile = %+v, want no organization and no campaigns", profile)
		}
	})
}

func TestSignInAgainIsTheSamePersonWithRefreshedDetails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{})

	first, err := svc.SignIn(ctx, googleIdentity())
	if err != nil {
		t.Fatalf("SignIn() error = %v", err)
	}

	// The same person, who has since changed their address and name, and
	// whose new address the provider has not verified.
	changed := googleIdentity()
	changed.Email, changed.EmailVerified, changed.DisplayName = "new-address@example.org", false, "Alex Person"
	second, err := svc.SignIn(ctx, changed)
	if err != nil {
		t.Fatalf("second SignIn() error = %v", err)
	}

	a, _ := svc.Authenticate(ctx, first.Token)
	b, err := svc.Authenticate(ctx, second.Token)
	if err != nil {
		t.Fatalf("Authenticate() error = %v", err)
	}
	if a.UserID != b.UserID {
		t.Fatalf("the same subject signed in as two users: %s and %s", a.UserID, b.UserID)
	}
	if first.Token == second.Token {
		t.Error("two sign-ins shared a session token")
	}

	user, err := dbgen.New(pool).GetUser(ctx, b.UserID)
	if err != nil {
		t.Fatalf("GetUser() error = %v", err)
	}
	if user.Email != "new-address@example.org" || user.EmailVerified || user.DisplayName != "Alex Person" {
		t.Errorf("user = %+v, want the refreshed email, unverified, and the new name", user)
	}
	var users int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if users != 1 {
		t.Errorf("%d users exist, want 1", users)
	}
}

func TestSignInIdentifiesPeopleBySubjectNotEmail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{})

	original, err := svc.SignIn(ctx, googleIdentity())
	if err != nil {
		t.Fatalf("SignIn() error = %v", err)
	}

	// A different account that now holds the same email address: for
	// instance, an address that was released and re-registered.
	impostor := googleIdentity()
	impostor.Subject = "9999999999"
	other, err := svc.SignIn(ctx, impostor)
	if err != nil {
		t.Fatalf("SignIn(other subject) error = %v", err)
	}

	// And the same subject string, from a different issuer.
	elsewhere := googleIdentity()
	elsewhere.Issuer = "https://other-issuer.example"
	third, err := svc.SignIn(ctx, elsewhere)
	if err != nil {
		t.Fatalf("SignIn(other issuer) error = %v", err)
	}

	seen := map[string]bool{}
	for _, session := range []auth.Session{original, other, third} {
		identity, err := svc.Authenticate(ctx, session.Token)
		if err != nil {
			t.Fatalf("Authenticate() error = %v", err)
		}
		seen[identity.UserID.String()] = true
	}
	if len(seen) != 3 {
		t.Errorf("three different identities became %d users, want 3: sharing an email must not merge accounts", len(seen))
	}
}

func TestSignInDefaultsTheDisplayName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{})

	unnamed := googleIdentity()
	unnamed.DisplayName = "   "
	session, err := svc.SignIn(ctx, unnamed)
	if err != nil {
		t.Fatalf("SignIn() error = %v", err)
	}
	identity, _ := svc.Authenticate(ctx, session.Token)
	profile, err := svc.Profile(ctx, identity.UserID)
	if err != nil {
		t.Fatalf("Profile() error = %v", err)
	}
	if profile.DisplayName != "person" {
		t.Errorf("display name = %q, want the part of the email before the @", profile.DisplayName)
	}
}

func TestSignInRejectsIncompleteIdentities(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := dbtest.NewPool(t)
	svc := auth.NewService(dbgen.New(pool), auth.Options{})

	tests := []struct {
		name   string
		change func(*auth.ExternalIdentity)
		want   error
	}{
		{"no issuer", func(i *auth.ExternalIdentity) { i.Issuer = "" }, auth.ErrIncompleteIdentity},
		{"no subject", func(i *auth.ExternalIdentity) { i.Subject = "" }, auth.ErrIncompleteIdentity},
		{"no email", func(i *auth.ExternalIdentity) { i.Email = "" }, auth.ErrInvalidEmail},
		{"an email that is not one", func(i *auth.ExternalIdentity) { i.Email = "not-an-address" }, auth.ErrInvalidEmail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			identity := googleIdentity()
			tt.change(&identity)
			if _, err := svc.SignIn(ctx, identity); !errors.Is(err, tt.want) {
				t.Errorf("SignIn() error = %v, want %v", err, tt.want)
			}
		})
	}

	var rows int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM sessions)`).Scan(&rows); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rows != 0 {
		t.Errorf("rejected sign-ins left %d rows behind", rows)
	}
}
