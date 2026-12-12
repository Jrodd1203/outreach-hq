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

	"github.com/Jrodd1203/outreach-hq/internal/config"
	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi"
)

const usage = `Usage: outreach-hq <command>

Commands:
  serve    Run the HTTP server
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

	switch args[0] {
	case "serve":
		if err := serve(ctx, getenv, stderr); err != nil {
			fmt.Fprintf(stderr, "outreach-hq: %v\n", err)
			return 1
		}
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stderr, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "outreach-hq: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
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

	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}
	logger.Info("http server listening",
		slog.String("addr", ln.Addr().String()),
		slog.String("env", string(cfg.Env)),
	)

	return httpapi.Serve(ctx, ln, httpapi.NewRouter(logger, pool), logger)
}

// newLogger writes JSON everywhere except development, where text is easier to read.
func newLogger(env config.Env, w io.Writer) *slog.Logger {
	if env == config.EnvDevelopment {
		return slog.New(slog.NewTextHandler(w, nil))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}
