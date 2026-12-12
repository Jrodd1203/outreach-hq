package httpapi

import "net/http"

// handleHealthz reports that the process is up. It checks no dependencies;
// readiness (database reachable, migrations current) is a separate probe.
func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
}
