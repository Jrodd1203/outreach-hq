package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"github.com/Jrodd1203/outreach-hq/api"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

const readyzTimeout = 2 * time.Second

// GetHealthz reports that the process is up. It checks no dependencies, so a
// database outage does not make the host restart a healthy process.
func (s *Server) GetHealthz(context.Context, apigen.GetHealthzRequestObject) (apigen.GetHealthzResponseObject, error) {
	return apigen.GetHealthz200JSONResponse{Status: apigen.Ok}, nil
}

// GetReadyz reports whether the process can serve requests: the database
// answers and its schema is current. The response never carries the failure
// reason; that goes to the log.
func (s *Server) GetReadyz(ctx context.Context, _ apigen.GetReadyzRequestObject) (apigen.GetReadyzResponseObject, error) {
	checkCtx, cancel := context.WithTimeout(ctx, readyzTimeout)
	defer cancel()

	if err := s.database.Ready(checkCtx); err != nil {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "readiness check failed",
			slog.String("dependency", "database"),
			slog.String("error", err.Error()),
		)
		return apigen.GetReadyz503JSONResponse{Status: apigen.Unavailable}, nil
	}
	return apigen.GetReadyz200JSONResponse{Status: apigen.Ready}, nil
}

// GetOpenAPISpec publishes the contract this server implements.
func (s *Server) GetOpenAPISpec(context.Context, apigen.GetOpenAPISpecRequestObject) (apigen.GetOpenAPISpecResponseObject, error) {
	return apigen.GetOpenAPISpec200ApplicationyamlResponse{
		Body:          bytes.NewReader(api.Spec),
		ContentLength: int64(len(api.Spec)),
	}, nil
}
