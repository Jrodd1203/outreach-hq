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

	"github.com/Jrodd1203/outreach-hq/internal/audit"
	"github.com/Jrodd1203/outreach-hq/internal/auth"
	"github.com/Jrodd1203/outreach-hq/internal/campaign"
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

// Options is everything the HTTP layer needs from the rest of the application.
type Options struct {
	Logger   *slog.Logger
	Database ReadinessChecker
	Auth     *auth.Service
	// Campaigns handles invitations and memberships.
	Campaigns *campaign.Service
	// AuditLog reads the record of who changed what.
	AuditLog *audit.Log
	// BaseURL is the public origin of the application, used to build the
	// links the API hands out, such as invitation links.
	BaseURL string
	// SecureCookies marks cookies HTTPS-only. Set it whenever the app is
	// served over HTTPS.
	SecureCookies bool
	// DevLogin registers POST /auth/dev-login, which signs in without proof
	// of identity. It must be set only in development.
	DevLogin bool
	// IdentityProvider registers GET /auth/login and GET /auth/callback.
	// Leave it unset when no identity provider is configured. Do not assign
	// a nil *auth.OIDC to it: an interface holding a nil pointer is not nil,
	// and the routes would be registered with nothing behind them.
	IdentityProvider IdentityProvider
}

// Server holds what handlers need and implements every operation in the contract.
type Server struct {
	logger        *slog.Logger
	database      ReadinessChecker
	auth          *auth.Service
	campaigns     *campaign.Service
	auditLog      *audit.Log
	baseURL       string
	secureCookies bool
	devLogin      bool
	// identityProvider is nil when none is configured.
	identityProvider IdentityProvider
}

var _ apigen.StrictServerInterface = (*Server)(nil)

// NewRouter builds the application's HTTP handler.
func NewRouter(opts Options) http.Handler {
	s := &Server{
		logger:        opts.Logger,
		database:      opts.Database,
		auth:          opts.Auth,
		campaigns:     opts.Campaigns,
		auditLog:      opts.AuditLog,
		baseURL:       opts.BaseURL,
		secureCookies: opts.SecureCookies,
		devLogin:      opts.DevLogin,

		identityProvider: opts.IdentityProvider,
	}

	r := chi.NewRouter()
	r.Use(requestLogger(opts.Logger))
	r.Use(recoverer(opts.Logger))
	r.Use(noStore)
	r.Use(limitBody)
	r.Use(rejectCrossOrigin())
	r.Use(s.authorize(r))
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusNotFound, "")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeProblem(w, http.StatusMethodNotAllowed, "")
	})

	if opts.DevLogin {
		r.Post("/auth/dev-login", s.handleDevLogin)
	}
	if s.identityProvider != nil {
		r.Get("/auth/login", s.handleLogin)
		r.Get("/auth/callback", s.handleCallback)
	}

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
