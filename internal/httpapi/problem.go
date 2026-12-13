package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/httpapi/apigen"
)

// writeProblem writes an RFC 9457 error response. The title is always the
// standard text for the status code; detail is optional and must be safe to
// show to any caller.
func writeProblem(w http.ResponseWriter, status int, detail string) {
	problem := apigen.Problem{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
	}
	if detail != "" {
		problem.Detail = &detail
	}

	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem)
}

// handleRequestError answers a request the generated code could not decode:
// a malformed body or a parameter of the wrong type.
//
// The underlying error can quote what the client sent, so it is neither
// logged nor returned. Only the offending parameter's name is echoed.
func (s *Server) handleRequestError(w http.ResponseWriter, _ *http.Request, err error) {
	detail := "The request could not be understood."

	var (
		invalidFormat *apigen.InvalidParamFormatError
		required      *apigen.RequiredParamError
		requiredHdr   *apigen.RequiredHeaderError
		tooMany       *apigen.TooManyValuesForParamError
	)
	switch {
	case errors.As(err, &invalidFormat):
		detail = "Invalid value for parameter " + invalidFormat.ParamName + "."
	case errors.As(err, &required):
		detail = "Missing required parameter " + required.ParamName + "."
	case errors.As(err, &requiredHdr):
		detail = "Missing required header " + requiredHdr.ParamName + "."
	case errors.As(err, &tooMany):
		detail = "Parameter " + tooMany.ParamName + " was given more than once."
	}
	writeProblem(w, http.StatusBadRequest, detail)
}

// handleResponseError answers when a handler returned an error it did not
// turn into a response. That is always a bug or an outage, so the caller gets
// a bare 500 and the cause goes to the log.
func (s *Server) handleResponseError(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.LogAttrs(r.Context(), slog.LevelError, "handler error",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.String("error", err.Error()),
	)
	writeProblem(w, http.StatusInternalServerError, "")
}
