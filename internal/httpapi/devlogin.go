package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Jrodd1203/outreach-hq/internal/auth"
)

// devLoginMaxBody bounds the request body: two short strings.
const devLoginMaxBody = 4 << 10

// handleDevLogin signs in as any email address with no proof of identity.
//
// It is deliberately not part of the API contract and is registered only when
// Options.DevLogin is set, which the binary does only in development. The
// auth service refuses independently, so both guards would have to fail for
// this to work in production.
func (s *Server) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, devLoginMaxBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeProblem(w, http.StatusBadRequest, `Expected a JSON object such as {"email": "lead@example.org"}.`)
		return
	}

	session, err := s.auth.DevLogin(r.Context(), body.Email, body.DisplayName)
	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		writeProblem(w, http.StatusUnprocessableEntity, "email must be a single email address.")
		return
	case errors.Is(err, auth.ErrDevLoginDisabled):
		writeProblem(w, http.StatusNotFound, "")
		return
	case err != nil:
		s.handleResponseError(w, r, err)
		return
	}

	http.SetCookie(w, s.sessionCookie(session))
	w.WriteHeader(http.StatusNoContent)
}
