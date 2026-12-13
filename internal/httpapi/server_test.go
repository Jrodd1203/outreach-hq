package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeDB is a ReadinessChecker whose answer the test controls. The zero value is ready.
type fakeDB struct{ err error }

func (f fakeDB) Ready(context.Context) error { return f.err }

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.Status != "ok" {
		t.Errorf("status field = %q, want ok", body.Status)
	}
}

func TestReadyz(t *testing.T) {
	tests := []struct {
		name       string
		db         fakeDB
		wantCode   int
		wantStatus string
	}{
		{"database reachable", fakeDB{}, http.StatusOK, "ready"},
		{"database not ready", fakeDB{err: errors.New("dial tcp: connection refused")}, http.StatusServiceUnavailable, "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))

			rec := httptest.NewRecorder()
			NewRouter(Options{Logger: logger, Database: tt.db}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantCode)
			}
			var body struct {
				Status string `json:"status"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not JSON: %v", err)
			}
			if body.Status != tt.wantStatus {
				t.Errorf("status field = %q, want %q", body.Status, tt.wantStatus)
			}
			if tt.db.err != nil {
				// The reason is for operators, not for whoever calls the probe.
				if strings.Contains(rec.Body.String(), "connection refused") {
					t.Errorf("response body exposed the failure reason: %s", rec.Body.String())
				}
				if !strings.Contains(logs.String(), "readiness check failed") {
					t.Errorf("failure was not logged: %s", logs.String())
				}
			}
		})
	}
}

func TestHealthzIgnoresDatabaseOutage(t *testing.T) {
	rec := httptest.NewRecorder()
	router := NewRouter(Options{Logger: discardLogger(), Database: fakeDB{err: errors.New("down")}})
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want %d: liveness must not depend on the database", rec.Code, http.StatusOK)
	}
}

func TestRouterRejectsUnknownRoutesAndMethods(t *testing.T) {
	router := NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}})
	tests := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
		if rec.Code != tt.want {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.path, rec.Code, tt.want)
		}
	}
}

func TestRequestLoggerOmitsQueryString(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	req := httptest.NewRequest(http.MethodGet, "/healthz?token=s3cret&q=person@example.com", nil)
	NewRouter(Options{Logger: logger, Database: fakeDB{}}).ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	if !strings.Contains(out, `"path":"/healthz"`) || !strings.Contains(out, `"status":200`) {
		t.Fatalf("log line missing path or status: %s", out)
	}
	for _, secret := range []string{"s3cret", "person@example.com", "token="} {
		if strings.Contains(out, secret) {
			t.Errorf("log line leaked %q: %s", secret, out)
		}
	}
}

func TestRecovererReturns500AndLogs(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	r := chi.NewRouter()
	r.Use(requestLogger(logger))
	r.Use(recoverer(logger))
	r.Get("/boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	decodeProblem(t, rec)
	if strings.Contains(rec.Body.String(), "kaboom") {
		t.Errorf("response exposed the panic value: %s", rec.Body.String())
	}
	out := buf.String()
	if !strings.Contains(out, "handler panic") || !strings.Contains(out, "kaboom") {
		t.Errorf("panic was not logged: %s", out)
	}
	if !strings.Contains(out, `"status":500`) {
		t.Errorf("request log did not record the 500: %s", out)
	}
}

func TestServeShutsDownGracefully(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}}), discardLogger())
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve() = %v, want nil after cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve() did not return after cancellation")
	}

	if resp, err := http.Get("http://" + ln.Addr().String() + "/healthz"); err == nil {
		resp.Body.Close()
		t.Error("server still accepting connections after shutdown")
	}
}
