package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/api"
	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

func get(t *testing.T, handler http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

// decodeProblem requires the response to be a well-formed RFC 9457 problem.
func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) apigen.Problem {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("Content-Type = %q, want application/problem+json", got)
	}
	var problem apigen.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("body is not a JSON problem: %v\n%s", err, rec.Body.String())
	}
	if problem.Status != rec.Code {
		t.Errorf("problem status = %d, want it to match the HTTP status %d", problem.Status, rec.Code)
	}
	if problem.Title != http.StatusText(rec.Code) {
		t.Errorf("problem title = %q, want %q", problem.Title, http.StatusText(rec.Code))
	}
	if problem.Type != "about:blank" {
		t.Errorf("problem type = %q, want about:blank", problem.Type)
	}
	return problem
}

func TestOpenAPISpecIsPublished(t *testing.T) {
	rec := get(t, NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}}), http.MethodGet, "/api/v1/openapi.yaml")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/yaml" {
		t.Errorf("Content-Type = %q, want application/yaml", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), api.Spec) {
		t.Error("published contract differs from api/openapi.yaml")
	}
	if !strings.HasPrefix(rec.Body.String(), "openapi: 3.") {
		t.Errorf("contract does not start with an OpenAPI 3 version line: %.40q", rec.Body.String())
	}
}

func TestErrorsUseProblemFormat(t *testing.T) {
	router := NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}})
	tests := []struct {
		name, method, path string
		want               int
	}{
		{"unknown route", http.MethodGet, "/nope", http.StatusNotFound},
		{"unknown route under the API prefix", http.MethodGet, "/api/v1/nope", http.StatusNotFound},
		{"wrong method", http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, router, tt.method, tt.path)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			decodeProblem(t, rec)
		})
	}
}

func TestResponsesAreNeverCacheable(t *testing.T) {
	router := NewRouter(Options{Logger: discardLogger(), Database: fakeDB{}})
	for _, path := range []string{"/healthz", "/readyz", "/api/v1/openapi.yaml", "/nope"} {
		rec := get(t, router, http.MethodGet, path)
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s: Cache-Control = %q, want no-store", path, got)
		}
	}
}

func TestRequestErrorNamesTheParameterButNotTheInput(t *testing.T) {
	s := &Server{logger: discardLogger()}
	tests := []struct {
		name       string
		err        error
		wantDetail string
	}{
		{
			"invalid parameter format",
			&apigen.InvalidParamFormatError{ParamName: "campaign_id", Err: errors.New(`invalid UUID "person@example.com"`)},
			"Invalid value for parameter campaign_id.",
		},
		{
			"missing parameter",
			&apigen.RequiredParamError{ParamName: "token"},
			"Missing required parameter token.",
		},
		{
			"anything else, such as a malformed body",
			errors.New(`invalid character 'p' in "person@example.com"`),
			"The request could not be understood.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.handleRequestError(rec, httptest.NewRequest(http.MethodGet, "/", nil), tt.err)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
			}
			problem := decodeProblem(t, rec)
			if problem.Detail == nil || *problem.Detail != tt.wantDetail {
				t.Errorf("detail = %v, want %q", problem.Detail, tt.wantDetail)
			}
			if strings.Contains(rec.Body.String(), "person@example.com") {
				t.Errorf("response echoed the client's input: %s", rec.Body.String())
			}
		})
	}
}

func TestResponseErrorIsLoggedAndHidden(t *testing.T) {
	var logs bytes.Buffer
	s := &Server{logger: slog.New(slog.NewJSONHandler(&logs, nil))}

	rec := httptest.NewRecorder()
	s.handleResponseError(rec, httptest.NewRequest(http.MethodGet, "/api/v1/thing", nil),
		errors.New("connection reset by database"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	problem := decodeProblem(t, rec)
	if problem.Detail != nil {
		t.Errorf("500 response carries a detail: %q", *problem.Detail)
	}
	if strings.Contains(rec.Body.String(), "database") {
		t.Errorf("response exposed the internal cause: %s", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "connection reset by database") {
		t.Errorf("cause was not logged: %s", logs.String())
	}
}
