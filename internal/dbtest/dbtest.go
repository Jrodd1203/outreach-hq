// Package dbtest supports integration tests that need a real PostgreSQL.
package dbtest

import (
	"os"
	"testing"
)

// EnvVar names the environment variable holding the test database URL.
const EnvVar = "TEST_DATABASE_URL"

// URL returns the test database URL. It skips the calling test when the
// variable is unset, so `go test ./...` works without a database, while
// `make test` and CI set it and run everything.
//
// A URL that is set but unreachable is not skipped: the test fails.
func URL(t testing.TB) string {
	t.Helper()
	url := os.Getenv(EnvVar)
	if url == "" {
		t.Skipf("%s is not set; skipping database integration test", EnvVar)
	}
	return url
}
