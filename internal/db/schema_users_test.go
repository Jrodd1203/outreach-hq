package db_test

import (
	"context"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
)

func TestUsersAreUnverifiedUnlessSaidOtherwise(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := openMigrated(t)
	q := dbgen.New(pool)

	plain, err := q.CreateUser(ctx, dbgen.CreateUserParams{
		OidcIssuer: "https://issuer.example", OidcSubject: "a", Email: "a@example.org", DisplayName: "A",
	})
	if err != nil {
		t.Fatalf("CreateUser() error = %v", err)
	}
	if plain.EmailVerified {
		t.Error("a user created without saying so is marked verified")
	}

	upserted, err := q.UpsertUserOnSignIn(ctx, dbgen.UpsertUserOnSignInParams{
		OidcIssuer: "https://issuer.example", OidcSubject: "a",
		Email: "a-new@example.org", DisplayName: "A Renamed", EmailVerified: true,
	})
	if err != nil {
		t.Fatalf("UpsertUserOnSignIn() error = %v", err)
	}
	if upserted.ID != plain.ID {
		t.Errorf("upsert created user %s, want it to update %s", upserted.ID, plain.ID)
	}
	if upserted.Email != "a-new@example.org" || upserted.DisplayName != "A Renamed" || !upserted.EmailVerified {
		t.Errorf("upserted = %+v, want the refreshed details", upserted)
	}
	if !upserted.CreatedAt.Equal(plain.CreatedAt) {
		t.Error("the upsert changed created_at")
	}
}
