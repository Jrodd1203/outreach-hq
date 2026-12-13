// Package httpapi is the HTTP layer: routing, middleware, and handlers.
//
// The routes and their request and response types are generated from
// api/openapi.yaml into the apigen package. Server implements the generated
// interface, so an operation added to the contract does not compile until it
// has a handler here.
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

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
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

// Server holds what handlers need and implements every operation in the contract.
type Server struct {
	logger   *slog.Logger
	database ReadinessChecker
}

var _ apigen.StrictServerInterface = (*Server)(nil)

// NewRouter builds the application's HTTP handler.
func NewRouter(logger *slog.Logger, database ReadinessChecker) http.Handler {
	s := &Server{logger: logger, database: database}

	r := chi.NewRouter()
	r.Use(requestLogger(logger))
	r.Use(recoverer(logger))
	r.Use(noStore)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusMethodNotAllowed, "")
	})

	strict := apigen.NewStrictHandlerWithOptions(s, nil, apigen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  s.handleRequestError,
		ResponseErrorHandlerFunc: s.handleResponseError,
	})
	return apigen.HandlerWithOptions(strict, apigen.ChiServerOptions{
		BaseRouter:       r,
		ErrorHandlerFunc: s.handleRequestError,
	})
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
