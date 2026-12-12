// Package httpapi is the HTTP layer: routing, middleware, and handlers.
//
// Domain packages never import this package.
package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 2 * time.Minute
	shutdownTimeout   = 15 * time.Second
)

// ReadinessChecker reports whether a dependency can serve the application.
// db.Readiness satisfies it.
type ReadinessChecker interface {
	Ready(ctx context.Context) error
}

// NewRouter builds the application's HTTP handler.
func NewRouter(logger *slog.Logger, database ReadinessChecker) http.Handler {
	r := chi.NewRouter()
	r.Use(requestLogger(logger))
	r.Use(recoverer(logger))

	r.Get("/healthz", handleHealthz)
	r.Get("/readyz", handleReadyz(logger, database))

	return r
}

// Serve accepts connections on ln until ctx is cancelled, then shuts down
// gracefully, letting in-flight requests finish. It returns nil on a clean
// shutdown.
func Serve(ctx context.Context, ln net.Listener, handler http.Handler, logger *slog.Logger) error {
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down http server")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
