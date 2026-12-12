package main

import (
	"bytes"
	"context"
	"net"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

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
			if got := run(context.Background(), tt.args, noEnv, &stderr); got != tt.wantCode {
				t.Errorf("exit code = %d, want %d", got, tt.wantCode)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestServeFailsOnInvalidConfig(t *testing.T) {
	getenv := func(k string) string {
		if k == "PORT" {
			return "not-a-port"
		}
		return ""
	}
	var stderr bytes.Buffer
	if got := run(context.Background(), []string{"serve"}, getenv, &stderr); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
	if !strings.Contains(stderr.String(), "PORT") {
		t.Errorf("stderr = %q, want it to name the bad variable", stderr.String())
	}
}

func TestServeStopsWhenContextIsCancelled(t *testing.T) {
	// A context that is already cancelled makes serve start, then shut down
	// cleanly at once.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	port := freePort(t)
	getenv := func(k string) string {
		switch k {
		case "APP_ENV":
			return "test"
		case "PORT":
			return port
		}
		return ""
	}

	var stderr bytes.Buffer
	if got := run(ctx, []string{"serve"}, getenv, &stderr); got != 0 {
		t.Errorf("exit code = %d, want 0; stderr: %s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "http server listening") {
		t.Errorf("stderr = %q, want a startup log line", stderr.String())
	}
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
