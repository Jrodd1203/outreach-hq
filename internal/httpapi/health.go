package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

const readyzTimeout = 2 * time.Second

// handleHealthz reports that the process is up. It checks no dependencies, so
// a database outage does not make the host restart a healthy process.
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeStatus(w, http.StatusOK, "ok")
}

// handleReadyz reports whether the process can serve requests: the database
// answers and its schema is current. The response body never carries the
// failure reason; that goes to the log.
func handleReadyz(logger *slog.Logger, database ReadinessChecker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyzTimeout)
		defer cancel()

		if err := database.Ready(ctx); err != nil {
			logger.LogAttrs(r.Context(), slog.LevelWarn, "readiness check failed",
				slog.String("dependency", "database"),
				slog.String("error", err.Error()),
			)
			writeStatus(w, http.StatusServiceUnavailable, "unavailable")
			return
		}
		writeStatus(w, http.StatusOK, "ready")
	}
}

func writeStatus(w http.ResponseWriter, code int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`{"status":"` + status + `"}` + "\n"))
}
