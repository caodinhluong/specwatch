package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
)

// userError is a failure caused by the request itself. Its message is safe to show to the caller.
type userError struct {
	status int
	msg    string
}

func (e *userError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &userError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) error {
	return &userError{status: http.StatusConflict, msg: fmt.Sprintf(format, args...)}
}

func forbidden(format string, args ...any) error {
	return &userError{status: http.StatusForbidden, msg: fmt.Sprintf(format, args...)}
}

// decodeOptionalJSON treats an empty body as "all defaults"; a malformed one is an error, not a silent default.
func decodeOptionalJSON(r *http.Request, dst any) error {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return badRequest("invalid JSON payload")
	}
	return nil
}

// internalError logs the real cause and answers with a generic message plus the request id, so database and
// storage error text never reaches API clients.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := middleware.GetReqID(r.Context())
	log.Printf("[specwatch-cp] %s %s failed (request %s): %v", r.Method, r.URL.Path, reqID, err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{
		"error":     "internal error",
		"requestId": reqID,
	})
}

// writeError maps an error to a response: request mistakes keep their message and status, a missing row
// becomes 404 with notFoundMsg, everything else is an opaque 500.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error, notFoundMsg string) {
	var ue *userError
	switch {
	case errors.As(err, &ue):
		writeJSON(w, ue.status, map[string]string{"error": ue.msg})
	case errors.Is(err, pgx.ErrNoRows):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": notFoundMsg})
	default:
		s.internalError(w, r, err)
	}
}
