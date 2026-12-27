package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The CI gate: a pipeline authenticates with a token that belongs to one suite, starts a run, waits for the
// result and fails the build when the run did not pass. A CI token can do nothing else: it is not a user, and
// runs of other suites do not exist for it.

const (
	ciTokenPrefix = "swci_" // lets secret scanners and people recognise a leaked token
	maxCIWait     = 55 * time.Second
)

type ciClient struct{ SuiteID, TokenName string }

type ciClientKey struct{}

// newToken returns a credential of 256 random bits. Only its hash is stored; because it cannot be guessed, an
// unsalted hash is enough and allows an indexed lookup.
func newToken(prefix string) (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(secret), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *Server) requireCIToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var c ciClient
		err := pgx.ErrNoRows
		if strings.HasPrefix(token, ciTokenPrefix) {
			err = s.Pool.QueryRow(r.Context(), `
				UPDATE ci_tokens SET last_used_at = NOW()
				WHERE token_hash = $1 AND revoked_at IS NULL
				RETURNING suite_id, name`, hashToken(token),
			).Scan(&c.SuiteID, &c.TokenName)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing, unknown or revoked CI token"})
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ciClientKey{}, c)))
	})
}

func ciClientFrom(r *http.Request) ciClient {
	c, _ := r.Context().Value(ciClientKey{}).(ciClient)
	return c
}

func (s *Server) handleCITriggerRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		GitSHA            string            `json:"gitSha"`
		GitBranch         string            `json:"gitBranch"`
		TargetOverrideURL string            `json:"targetOverrideUrl"`
		VarOverrides      map[string]string `json:"varOverrides"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	c := ciClientFrom(r)
	runID, totalJobs, err := s.triggerRunForSuite(r.Context(), c.SuiteID, triggerRunReq{
		TriggerSource:     "ci",
		GitSHA:            body.GitSHA,
		GitBranch:         body.GitBranch,
		TargetOverrideURL: body.TargetOverrideURL,
		VarOverrides:      body.VarOverrides,
	})
	if err != nil {
		s.writeError(w, r, err, "suite not found")
		return
	}
	s.recordAudit(r.Context(), "ci:"+c.TokenName, "run.triggered", "run", runID, map[string]any{"suiteId": c.SuiteID, "totalJobs": totalJobs})
	writeJSON(w, http.StatusAccepted, map[string]any{"runId": runID, "totalJobs": totalJobs, "status": "queued"})
}

// loadCIRun reads a run of the token's own suite; any other run is pgx.ErrNoRows.
func (s *Server) loadCIRun(r *http.Request) (runDTO, error) {
	runID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(runID); err != nil {
		return runDTO{}, badRequest("invalid run id")
	}
	rows, err := s.Pool.Query(r.Context(), runSelectSQL+` WHERE r.id = $1 AND r.suite_id = $2`, runID, ciClientFrom(r).SuiteID)
	if err != nil {
		return runDTO{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanRun)
}

// handleCIRunStatus answers as soon as the run has finished, or after ?wait=<seconds> with finished=false, so a
// pipeline needs one cheap request a minute instead of a polling loop.
//
// ponytail: each waiting request re-reads the run once a second. That is fine for tens of pipelines; subscribe
// to the run.updated event instead when there are hundreds.
func (s *Server) handleCIRunStatus(w http.ResponseWriter, r *http.Request) {
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		sec, err := strconv.Atoi(v)
		if err != nil || sec < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "wait must be a number of seconds"})
			return
		}
		wait = min(time.Duration(sec)*time.Second, maxCIWait)
	}
	deadline := time.Now().Add(wait)
	for {
		run, err := s.loadCIRun(r)
		if err != nil {
			s.writeError(w, r, err, "run not found")
			return
		}
		finished := run.Status != "queued" && run.Status != "running"
		if finished || !time.Now().Before(deadline) {
			writeJSON(w, http.StatusOK, map[string]any{
				"runId":            run.ID,
				"status":           run.Status,
				"finished":         finished,
				"reviewState":      run.ReviewState,
				"totalJobs":        run.TotalJobs,
				"passedJobs":       run.PassedJobs,
				"failedJobs":       run.FailedJobs,
				"visualDiffsCount": run.VisualDiffsCount,
				"rejectedJobs":     run.RejectedJobs,
			})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-s.Stopping:
			deadline = time.Now() // answer with the current state; the pipeline asks again
		case <-time.After(time.Second):
		}
	}
}

func (s *Server) handleCIRunJUnit(w http.ResponseWriter, r *http.Request) {
	run, err := s.loadCIRun(r)
	if err != nil {
		s.writeError(w, r, err, "run not found")
		return
	}
	full, jobs, err := s.fetchRunAndJobs(r.Context(), run.ID)
	if err != nil {
		s.writeError(w, r, err, "run not found")
		return
	}
	s.writeJUnit(w, r, full, jobs)
}

// --- Token management (admin) ---

type ciTokenDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedBy  string     `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
}

func (s *Server) handleListCITokens(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	rows, err := s.Pool.Query(r.Context(), `
		SELECT id, name, created_by, created_at, last_used_at FROM ci_tokens
		WHERE suite_id = $1 AND revoked_at IS NULL ORDER BY created_at DESC`, suiteID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	tokens, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ciTokenDTO])
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateCIToken(w http.ResponseWriter, r *http.Request) {
	suiteID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(suiteID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite id"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeOptionalJSON(r, &body); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required (at most 100 bytes)"})
		return
	}
	token, err := newToken(ciTokenPrefix)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := auth.UserFromContext(r.Context())

	t := ciTokenDTO{Name: name, CreatedBy: u.Email}
	err = s.Pool.QueryRow(r.Context(), `
		INSERT INTO ci_tokens (suite_id, name, token_hash, created_by)
		SELECT id, $2, $3, $4 FROM suites WHERE id = $1
		RETURNING id, created_at`, suiteID, name, hashToken(token), u.Email,
	).Scan(&t.ID, &t.CreatedAt)
	if err != nil {
		s.writeError(w, r, err, "suite not found")
		return
	}
	s.recordAudit(r.Context(), u.Email, "ci_token.created", "suite", suiteID, map[string]any{"tokenId": t.ID, "name": name})
	// The only time the token itself is ever shown.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "ciToken": t})
}

func (s *Server) handleRevokeCIToken(w http.ResponseWriter, r *http.Request) {
	suiteID, tokenID := chi.URLParam(r, "id"), chi.URLParam(r, "tokenId")
	_, err1 := uuid.Parse(suiteID)
	_, err2 := uuid.Parse(tokenID)
	if err1 != nil || err2 != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid suite or token id"})
		return
	}
	var name string
	err := s.Pool.QueryRow(r.Context(), `
		UPDATE ci_tokens SET revoked_at = NOW()
		WHERE id = $1 AND suite_id = $2 AND revoked_at IS NULL RETURNING name`, tokenID, suiteID,
	).Scan(&name)
	if err != nil {
		s.writeError(w, r, err, "CI token not found")
		return
	}
	u := auth.UserFromContext(r.Context())
	s.recordAudit(r.Context(), u.Email, "ci_token.revoked", "suite", suiteID, map[string]any{"tokenId": tokenID, "name": name})
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}
