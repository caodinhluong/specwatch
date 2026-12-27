package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	if r.Context().Err() != nil {
		// The caller left, which cancels our own work and usually causes the error. Nobody reads the answer, and
		// one impatient caller is no failure of ours; many of them mean that something here is slow.
		slog.WarnContext(r.Context(), "the caller left before the answer", "method", r.Method, "path", r.URL.Path, "error", err)
		w.WriteHeader(statusClientClosedRequest)
		return
	}
	reqID := middleware.GetReqID(r.Context())
	slog.ErrorContext(r.Context(), "request failed", "method", r.Method, "path", r.URL.Path, "error", err)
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
