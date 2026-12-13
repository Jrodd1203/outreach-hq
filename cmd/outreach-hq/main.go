// Command outreach-hq is the single binary for the outreach tracker.
//
// This file does flag parsing and wiring only. Behavior lives in internal/.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/config"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/db/dbgen"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi"
)

const usage = `Usage: outreach-hq <command>

Commands:
  serve    Run the HTTP server
  migrate  Apply pending database migrations
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stderr)
	stop()
	os.Exit(code)
}

// run executes one command and returns the process exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	var command func(context.Context, func(string) string, io.Writer) error
	switch args[0] {
	case "serve":
		command = serve
	case "migrate":
		command = migrate
	case "help", "-h", "--help":
		fmt.Fprint(stderr, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "outreach-hq: unknown command %q\n\n%s", args[0], usage)
		return 2
	}

	if err := command(ctx, getenv, stderr); err != nil {
		fmt.Fprintf(stderr, "outreach-hq: %v\n", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, getenv func(string) string, logOutput io.Writer) error {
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
	router := httpapi.NewRouter(httpapi.Options{
		Logger:   logger,
		Database: db.Readiness{Pool: pool, Migrator: migrator},
		Auth: auth.NewService(dbgen.New(pool), auth.Options{
			AllowDevLogin: devLogin,
		}),
		SecureCookies: cfg.SecureCookies(),
		DevLogin:      devLogin,
	})
	return httpapi.Serve(ctx, ln, router, logger)
}

func migrate(ctx context.Context, getenv func(string) string, logOutput io.Writer) error {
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

// newLogger writes JSON everywhere except development, where text is easier to read.
func newLogger(env config.Env, w io.Writer) *slog.Logger {
	if env == config.EnvDevelopment {
		return slog.New(slog.NewTextHandler(w, nil))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}
