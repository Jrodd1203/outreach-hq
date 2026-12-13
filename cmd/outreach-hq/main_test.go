package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func noEnv(string) string { return "" }

func envFrom(pairs map[string]string) func(string) string {
	return func(k string) string { return pairs[k] }
}

func TestRunExitCodes(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{"no command prints usage", nil, 2, "Usage: outreach-hq"},
		{"unknown command", []string{"frobnicate"}, 2, `unknown command "frobnicate"`},
		{"help", []string{"help"}, 0, "Usage: outreach-hq"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := run(context.Background(), tt.args, noEnv, io.Discard, &stderr); got != tt.wantCode {
				t.Errorf("exit code = %d, want %d", got, tt.wantCode)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestServeFailsOnInvalidConfig(t *testing.T) {
	getenv := envFrom(map[string]string{"PORT": "not-a-port"})

	var stderr bytes.Buffer
	if got := run(context.Background(), []string{"serve"}, getenv, io.Discard, &stderr); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	for _, want := range []string{"PORT", "DATABASE_URL is required"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr = %q, want it to mention %q", stderr.String(), want)
		}
	}
}

func TestServeFailsWhenDatabaseIsUnreachable(t *testing.T) {
	// freePort returns a port nothing listens on, so the connection is refused.
	databaseURL := fmt.Sprintf(
		"postgres://app:hunter2secret@127.0.0.1:%s/db?sslmode=disable&connect_timeout=2", freePort(t))
	getenv := envFrom(map[string]string{
		"APP_ENV":      "test",
		"APP_BASE_URL": "http://localhost",
		"PORT":         freePort(t),
		"DATABASE_URL": databaseURL,
	})

	var stderr bytes.Buffer
	if got := run(context.Background(), []string{"serve"}, getenv, io.Discard, &stderr); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	if !strings.Contains(stderr.String(), "connect to database") {
		t.Errorf("stderr = %q, want it to report the database connection", stderr.String())
	}
	if strings.Contains(stderr.String(), "hunter2secret") {
		t.Errorf("stderr leaked the database password: %q", stderr.String())
	}
}

func TestMigrateAppliesMigrationsAndCanRunAgain(t *testing.T) {
	getenv := envFrom(map[string]string{
		"APP_ENV":      "test",
		"APP_BASE_URL": "http://localhost",
		"DATABASE_URL": dbtest.NewDatabase(t),
	})
	migrateOnce := func() string {
		t.Helper()
		var stderr bytes.Buffer
		if got := run(context.Background(), []string{"migrate"}, getenv, io.Discard, &stderr); got != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", got, stderr.String())
		}
		if !strings.Contains(stderr.String(), "database migrations complete") {
			t.Fatalf("stderr = %q, want a completion log line", stderr.String())
		}
		return stderr.String()
	}

	if first := migrateOnce(); strings.Contains(first, `"applied":0`) {
		t.Errorf("first run applied nothing on an empty database: %s", first)
	}
	if second := migrateOnce(); !strings.Contains(second, `"applied":0`) {
		t.Errorf("second run should apply nothing: %s", second)
	}
}

func TestMigrateFailsWhenDatabaseIsUnreachable(t *testing.T) {
	databaseURL := fmt.Sprintf(
		"postgres://app:hunter2secret@127.0.0.1:%s/db?sslmode=disable&connect_timeout=2", freePort(t))
	getenv := envFrom(map[string]string{
		"APP_ENV": "test", "APP_BASE_URL": "http://localhost", "DATABASE_URL": databaseURL,
	})

	var stderr bytes.Buffer
	if got := run(context.Background(), []string{"migrate"}, getenv, io.Discard, &stderr); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	if strings.Contains(stderr.String(), "hunter2secret") {
		t.Errorf("stderr leaked the database password: %q", stderr.String())
	}
}

func TestServeWarnsWhenMigrationsArePending(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &notifyingBuffer{signal: "http server listening", notify: cancel}

	getenv := envFrom(map[string]string{
		"APP_ENV":      "test",
		"APP_BASE_URL": "http://localhost",
		"PORT":         freePort(t),
		"DATABASE_URL": dbtest.NewDatabase(t), // empty: nothing applied
	})

	if got := run(ctx, []string{"serve"}, getenv, io.Discard, stderr); got != 0 {
		t.Errorf("exit code = %d, want 0; stderr: %s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "migrations are pending") {
		t.Errorf("stderr = %q, want a pending-migrations warning", stderr.String())
	}
}

func TestStartMigratesAndThenServes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &notifyingBuffer{signal: "http server listening", notify: cancel}

	getenv := envFrom(map[string]string{
		"APP_ENV":      "test",
		"APP_BASE_URL": "http://localhost",
		"PORT":         freePort(t),
		"DATABASE_URL": dbtest.NewDatabase(t), // empty: nothing applied yet
	})

	if got := run(ctx, []string{"start"}, getenv, io.Discard, stderr); got != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", got, stderr.String())
	}
	logged := stderr.String()
	if !strings.Contains(logged, "database migrations complete") || strings.Contains(logged, `"applied":0`) {
		t.Errorf("start did not apply migrations to an empty database: %s", logged)
	}
	// Having migrated, the server must not then complain that it needs to.
	if strings.Contains(logged, "migrations are pending") {
		t.Errorf("the server reports pending migrations after start migrated: %s", logged)
	}
	if strings.Index(logged, "database migrations complete") > strings.Index(logged, "http server listening") {
		t.Errorf("the server began listening before migrations finished: %s", logged)
	}
}

func TestStartDoesNotServeWhenMigrationFails(t *testing.T) {
	databaseURL := fmt.Sprintf(
		"postgres://app:hunter2secret@127.0.0.1:%s/db?sslmode=disable&connect_timeout=2", freePort(t))
	getenv := envFrom(map[string]string{
		"APP_ENV": "test", "APP_BASE_URL": "http://localhost", "PORT": freePort(t), "DATABASE_URL": databaseURL,
	})

	var stderr bytes.Buffer
	if got := run(context.Background(), []string{"start"}, getenv, io.Discard, &stderr); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	if strings.Contains(stderr.String(), "http server listening") {
		t.Errorf("the server started although migration failed: %s", stderr.String())
	}
}

func TestServeStopsWhenContextIsCancelled(t *testing.T) {
	databaseURL := dbtest.NewDatabase(t)

	// Cancel once the server is up: serve starts, then shuts down cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	stderr := &notifyingBuffer{signal: "http server listening", notify: cancel}

	getenv := envFrom(map[string]string{
		"APP_ENV":      "test",
		"APP_BASE_URL": "http://localhost",
		"PORT":         freePort(t),
		"DATABASE_URL": databaseURL,
	})

	if got := run(ctx, []string{"serve"}, getenv, io.Discard, stderr); got != 0 {
		t.Errorf("exit code = %d, want 0; stderr: %s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "http server listening") {
		t.Errorf("stderr = %q, want a startup log line", stderr.String())
	}
}

// notifyingBuffer collects output and calls notify the first time signal
// appears in it. It lets a test react to a log line without sleeping.
type notifyingBuffer struct {
	bytes.Buffer
	signal string
	notify func()
	done   bool
}

func (b *notifyingBuffer) Write(p []byte) (int, error) {
	n, err := b.Buffer.Write(p)
	if !b.done && strings.Contains(b.Buffer.String(), b.signal) {
		b.done = true
		b.notify()
	}
	return n, err
}

// freePort asks the OS for an unused TCP port. Configuration rejects port 0,
// so the test cannot ask serve to pick one itself.
func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("parse listener address: %v", err)
	}
	return port
}
