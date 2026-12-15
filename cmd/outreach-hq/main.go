// Command outreach-hq is the single binary for the outreach tracker.
//
// This file does flag parsing and wiring only. Behavior lives in internal/.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	// Campaigns are configured with IANA time zone names. Embedding the zone
	// database means that works in container images that do not ship one.
	_ "time/tzdata"

	"github.com/google/uuid"

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/campaign"
	"github.com/Jrodd1203/outreach-hq/internal/config"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi"
	"github.com/Jrodd1203/outreach-hq/internal/ingest"
	"github.com/Jrodd1203/outreach-hq/internal/mail"
)

const usage = `Usage: outreach-hq <command>

Commands:
  start      Apply pending database migrations, then run the HTTP server
  serve      Run the HTTP server without touching the database schema
  migrate    Apply pending database migrations, then exit
  bootstrap  Create the organization and print a one-time admin invitation link
               -org NAME           name of the organization (needed the first time)
               -admin-email EMAIL  address of the person who will be the first admin
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// invocation is what a command gets to work with.
type invocation struct {
	args   []string
	getenv func(string) string
	// stdout is for a command's result. stderr is for logs and errors.
	stdout io.Writer
	stderr io.Writer
}

// usageError is a mistake in how a command was called, as opposed to a
// failure while running it. It exits with status 2, like the flag package.
type usageError struct{ message string }

func (e usageError) Error() string { return e.message }

// run executes one command and returns the process exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	var command func(context.Context, invocation) error
	switch args[0] {
	case "start":
		command = start
	case "serve":
		command = serve
	case "migrate":
		command = migrate
	case "bootstrap":
		command = bootstrap
	case "help", "-h", "--help":
		fmt.Fprint(stderr, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "outreach-hq: unknown command %q\n\n%s", args[0], usage)
		return 2
	}

	err := command(ctx, invocation{args: args[1:], getenv: getenv, stdout: stdout, stderr: stderr})
	var usageErr usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &usageErr):
		fmt.Fprintf(stderr, "outreach-hq %s: %v\n\n%s", args[0], err, usage)
		return 2
	default:
		fmt.Fprintf(stderr, "outreach-hq: %v\n", err)
		return 1
	}
}

// noArgs rejects stray arguments for commands that take none.
func noArgs(inv invocation) error {
	if len(inv.args) > 0 {
		return usageError{fmt.Sprintf("unexpected argument %q", inv.args[0])}
	}
	return nil
}

// start migrates and then serves. It is what a single-container deployment
// runs: one command, no separate migration step to forget. Running several
// instances is still safe, because migrations take a database lock and the
// instances that lose the race find nothing left to apply.
//
// Deployments that want schema changes to be a separate, deliberate step run
// migrate and serve themselves.
func start(ctx context.Context, inv invocation) error {
	if err := migrate(ctx, inv); err != nil {
		return err
	}
	return serve(ctx, inv)
}

func serve(ctx context.Context, inv invocation) error {
	if err := noArgs(inv); err != nil {
		return err
	}
	getenv, logOutput := inv.getenv, inv.stderr

	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	logger := newLogger(cfg.Env, logOutput)

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	migrator, err := db.NewMigrator(pool)
	if err != nil {
		return err
	}
	// Serving does not migrate. A schema that is behind keeps /readyz failing,
	// and this warning tells the operator why.
	if pending, err := migrator.Pending(ctx); err != nil {
		return err
	} else if pending {
		logger.Warn(db.ErrMigrationsPending.Error())
	}

	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}
	logger.Info("http server listening",
		slog.String("addr", ln.Addr().String()),
		slog.String("env", string(cfg.Env)),
	)

	devLogin := cfg.Env == config.EnvDevelopment
	if devLogin {
		logger.Warn("dev login is enabled: anyone who can reach this server can sign in as anyone")
	}
	// Left nil without configuration, so the sign-in routes are not registered.
	var identityProvider httpapi.IdentityProvider
	if cfg.OIDCConfigured() {
		identityProvider = auth.NewOIDC(auth.OIDCConfig{
			IssuerURL:    cfg.OIDCIssuerURL,
			ClientID:     cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret,
			RedirectURL:  cfg.OIDCRedirectURL(),
		})
	} else {
		logger.Warn("no identity provider is configured: OIDC_ISSUER_URL, OIDC_CLIENT_ID, and OIDC_CLIENT_SECRET are unset")
	}

	ingestion := ingest.NewService(pool)
	router := httpapi.NewRouter(httpapi.Options{
		Logger:   logger,
		Database: db.Readiness{Pool: pool, Migrator: migrator},
		Auth: auth.NewService(dbgen.New(pool), auth.Options{
			AllowDevLogin: devLogin,
		}),
		Campaigns: campaign.NewService(pool, campaign.Options{
			Logger: logger,
			Reclassify: func(ctx context.Context, campaignID uuid.UUID) error {
				_, err := ingestion.Reclassify(ctx, campaignID)
				return err
			},
		}),
		AuditLog:         audit.NewLog(pool),
		BaseURL:          cfg.BaseURL,
		SecureCookies:    cfg.SecureCookies(),
		DevLogin:         devLogin,
		IdentityProvider: identityProvider,
	})
	return httpapi.Serve(ctx, ln, router, logger)
}

func migrate(ctx context.Context, inv invocation) error {
	if err := noArgs(inv); err != nil {
		return err
	}
	getenv, logOutput := inv.getenv, inv.stderr

	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	logger := newLogger(cfg.Env, logOutput)

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	migrator, err := db.NewMigrator(pool)
	if err != nil {
		return err
	}
	applied, err := migrator.Up(ctx)
	if err != nil {
		return err
	}
	logger.Info("database migrations complete", slog.Int("applied", applied))
	return nil
}

// bootstrap creates the organization and prints the link that makes someone
// its first admin. The link is a secret, so it goes to stdout for the operator
// and never through the logger.
func bootstrap(ctx context.Context, inv invocation) error {
	flags := flag.NewFlagSet("bootstrap", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // errors are reported once, by run
	organization := flags.String("org", "", "")
	adminEmail := flags.String("admin-email", "", "")
	if err := flags.Parse(inv.args); err != nil {
		return usageError{err.Error()}
	}
	if flags.NArg() > 0 {
		return usageError{fmt.Sprintf("unexpected argument %q", flags.Arg(0))}
	}
	if *adminEmail == "" {
		return usageError{"-admin-email is required"}
	}

	cfg, err := config.Load(inv.getenv)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	migrator, err := db.NewMigrator(pool)
	if err != nil {
		return err
	}
	if pending, err := migrator.Pending(ctx); err != nil {
		return err
	} else if pending {
		return db.ErrMigrationsPending
	}

	result, err := campaign.NewService(pool, campaign.Options{}).Bootstrap(ctx, *organization, *adminEmail)
	switch {
	case errors.Is(err, campaign.ErrOrganizationNameRequired):
		return usageError{"-org is required the first time, to name the organization"}
	case errors.Is(err, mail.ErrInvalidAddress):
		return usageError{"-admin-email must be a single email address"}
	case errors.Is(err, campaign.ErrAlreadyBootstrapped):
		return errors.New("this deployment already has an active admin; ask an admin to invite you from inside the application")
	case err != nil:
		return err
	}

	if result.Created {
		fmt.Fprintf(inv.stdout, "Created organization %q.\n\n", result.OrganizationName)
	} else {
		fmt.Fprintf(inv.stdout, "Organization %q already exists and has no active admin.\n", result.OrganizationName)
		fmt.Fprint(inv.stdout, "Earlier bootstrap links have been cancelled.\n\n")
	}
	fmt.Fprint(inv.stdout, "Send this link to the first admin. It works once and expires ")
	fmt.Fprintf(inv.stdout, "%s.\n", result.Invitation.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprint(inv.stdout, "Whoever opens it and signs in becomes an admin, so send it privately.\n\n")
	fmt.Fprintf(inv.stdout, "  %s\n", campaign.InvitationLink(cfg.BaseURL, result.Invitation.Token))
	return nil
}

// newLogger writes JSON everywhere except development, where text is easier to read.
func newLogger(env config.Env, w io.Writer) *slog.Logger {
	if env == config.EnvDevelopment {
		return slog.New(slog.NewTextHandler(w, nil))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}
