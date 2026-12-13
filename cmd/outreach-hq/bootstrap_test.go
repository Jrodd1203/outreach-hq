package main

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

var invitationLinkPattern = regexp.MustCompile(`https://outreach\.example\.org/invite#token=([A-Za-z0-9_-]{43})\b`)

// migratedEnv returns a getenv for a fresh, migrated database, and a pool on it.
func migratedEnv(t *testing.T) (func(string) string, *pgxpool.Pool) {
	t.Helper()
	databaseURL := dbtest.NewDatabase(t)
	getenv := envFrom(map[string]string{
		"APP_ENV":            "production",
		"APP_BASE_URL":       "https://outreach.example.org",
		"OIDC_ISSUER_URL":    "https://accounts.example",
		"OIDC_CLIENT_ID":     "test-client-id",
		"OIDC_CLIENT_SECRET": "not-a-real-client-secret",
		"DATABASE_URL":       databaseURL,
	})

	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"migrate"}, getenv, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("migrate exit code = %d; stderr: %s", code, stderr.String())
	}

	pool, err := db.Open(context.Background(), databaseURL)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(pool.Close)
	return getenv, pool
}

func TestBootstrapPrintsAWorkingInvitationLink(t *testing.T) {
	ctx := context.Background()
	getenv, pool := migratedEnv(t)

	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"bootstrap", "-org", "Example Org", "-admin-email", "admin@example.org"}, getenv, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}

	match := invitationLinkPattern.FindStringSubmatch(stdout.String())
	if match == nil {
		t.Fatalf("stdout has no invitation link on the configured base URL:\n%s", stdout.String())
	}
	inviteToken := match[1]

	if !strings.Contains(stdout.String(), `Created organization "Example Org"`) {
		t.Errorf("stdout does not confirm the organization:\n%s", stdout.String())
	}
	// The link is a secret: it must reach the operator and nothing else.
	if strings.Contains(stderr.String(), inviteToken) {
		t.Error("the invitation token was written to stderr, where logs go")
	}

	preview, err := campaign.NewService(pool, campaign.Options{}).LookupInvitation(ctx, inviteToken)
	if err != nil {
		t.Fatalf("the printed link does not work: %v", err)
	}
	if preview.OrganizationName != "Example Org" || !preview.GrantsAdmin {
		t.Errorf("preview = %+v, want an admin invitation to Example Org", preview)
	}

	t.Run("running it again replaces the link and says so", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run(ctx, []string{"bootstrap", "-admin-email", "admin@example.org"}, getenv, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		second := invitationLinkPattern.FindStringSubmatch(stdout.String())
		if second == nil || second[1] == inviteToken {
			t.Fatalf("second run did not print a new link:\n%s", stdout.String())
		}
		if !strings.Contains(stdout.String(), "Earlier bootstrap links have been cancelled") {
			t.Errorf("stdout does not say the earlier link was cancelled:\n%s", stdout.String())
		}
	})
}

func TestBootstrapIsRefusedOnceAnAdminExists(t *testing.T) {
	ctx := context.Background()
	getenv, pool := migratedEnv(t)

	var stdout bytes.Buffer
	if code := run(ctx, []string{"bootstrap", "-org", "Example Org", "-admin-email", "admin@example.org"}, getenv, &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("bootstrap exit code = %d", code)
	}
	inviteToken := invitationLinkPattern.FindStringSubmatch(stdout.String())[1]

	var userID uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
		 VALUES ('https://issuer.example', 's', 'admin@example.org', 'Admin') RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	svc := campaign.NewService(pool, campaign.Options{})
	if err := svc.AcceptInvitation(ctx, inviteToken, userID); err != nil {
		t.Fatalf("AcceptInvitation() error = %v", err)
	}

	stdout.Reset()
	var stderr bytes.Buffer
	code := run(ctx, []string{"bootstrap", "-org", "Example Org", "-admin-email", "intruder@example.org"}, getenv, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "already has an active admin") {
		t.Errorf("stderr = %q, want it to explain why", stderr.String())
	}
	if invitationLinkPattern.MatchString(stdout.String()) {
		t.Error("a refused bootstrap printed an invitation link")
	}
}

func TestBootstrapUsageErrors(t *testing.T) {
	getenv, _ := migratedEnv(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no admin email", []string{"bootstrap", "-org", "Example Org"}, "-admin-email is required"},
		{"no organization name the first time", []string{"bootstrap", "-admin-email", "admin@example.org"}, "-org is required the first time"},
		{"invalid email", []string{"bootstrap", "-org", "Example Org", "-admin-email", "nope"}, "must be a single email address"},
		{"unknown flag", []string{"bootstrap", "-force"}, "flag provided but not defined"},
		{"stray argument", []string{"bootstrap", "-admin-email", "admin@example.org", "extra"}, `unexpected argument "extra"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), tt.args, getenv, &stdout, &stderr); code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.want)
			}
			if !strings.Contains(stderr.String(), "Usage: outreach-hq") {
				t.Errorf("stderr does not show usage after a usage error: %q", stderr.String())
			}
			if invitationLinkPattern.MatchString(stdout.String()) {
				t.Error("a usage error still printed an invitation link")
			}
		})
	}
}

func TestBootstrapRequiresAMigratedDatabase(t *testing.T) {
	getenv := envFrom(map[string]string{
		"APP_ENV":            "production",
		"APP_BASE_URL":       "https://outreach.example.org",
		"OIDC_ISSUER_URL":    "https://accounts.example",
		"OIDC_CLIENT_ID":     "test-client-id",
		"OIDC_CLIENT_SECRET": "not-a-real-client-secret",
		"DATABASE_URL":       dbtest.NewDatabase(t), // empty: nothing applied
	})

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"bootstrap", "-org", "Example Org", "-admin-email", "admin@example.org"}, getenv, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "migrations are pending") {
		t.Errorf("stderr = %q, want it to say migrations are pending", stderr.String())
	}
}

func TestServeAndMigrateRejectStrayArguments(t *testing.T) {
	for _, command := range []string{"serve", "migrate"} {
		var stderr bytes.Buffer
		if code := run(context.Background(), []string{command, "extra"}, noEnv, &bytes.Buffer{}, &stderr); code != 2 {
			t.Errorf("%s extra: exit code = %d, want 2", command, code)
		}
		if !strings.Contains(stderr.String(), `unexpected argument "extra"`) {
			t.Errorf("%s extra: stderr = %q", command, stderr.String())
		}
	}
}
