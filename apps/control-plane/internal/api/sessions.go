package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/caodinhluong/specwatch/control-plane/internal/demo"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A session is a row in the sessions table. The access token names it and every request looks it up, so signing
// out, disabling an account or changing a role takes effect on the next request, not when a token expires.

const (
	minPasswordLen = 12
	maxPasswordLen = 256
	// Two browser tabs may refresh with the same token at the same moment, and an answer can get lost. Within
	// this time the previous refresh token is still accepted; later it is treated as stolen.
	refreshGrace = 30 * time.Second
)

var errSignedOut = &userError{status: http.StatusUnauthorized, msg: "session expired, please sign in again"}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || len(email) > 254 {
		return "", badRequest("a valid email address is required")
	}
	return email, nil
}

func normalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if len(name) < 2 || len(name) > 100 {
		return "", badRequest("name must be 2 to 100 bytes long")
	}
	return name, nil
}

func checkNewPassword(password string) error {
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return badRequest("password must be %d to %d bytes long", minPasswordLen, maxPasswordLen)
	}
	return nil
}

func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, err := auth.VerifyToken(auth.BearerToken(r), s.Cfg.JWTSecret, "access", time.Now())
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing, invalid or expired token"})
			return
		}
		u, err := s.sessionUser(r.Context(), claims.Session)
		if err != nil {
			s.writeError(w, r, err, "")
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), u)))
	})
}

// sessionUser returns the account behind a live session as it is now, or errSignedOut.
func (s *Server) sessionUser(ctx context.Context, sessionID string) (*auth.User, error) {
	u := auth.User{SessionID: sessionID}
	err := s.Pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.role
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1 AND s.expires_at > NOW() AND u.disabled_at IS NULL`, sessionID,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errSignedOut
	}
	return &u, err
}

type tokenPair struct {
	User         userDTO `json:"user"`
	AccessToken  string  `json:"accessToken"`
	RefreshToken string  `json:"refreshToken"`
	ExpiresIn    int     `json:"expiresIn"`
}

func (s *Server) issueTokens(u userDTO, sessionID string, generation int) (tokenPair, error) {
	now := time.Now()
	access, err := auth.SignToken(auth.Claims{Session: sessionID, Type: "access"}, s.Cfg.JWTSecret, s.Cfg.JWTExpiresInSec, now)
	if err != nil {
		return tokenPair{}, err
	}
	refresh, err := auth.SignToken(auth.Claims{Session: sessionID, Generation: generation, Type: "refresh"},
		s.Cfg.JWTSecret, s.Cfg.RefreshExpiresInSec, now)
	return tokenPair{User: u, AccessToken: access, RefreshToken: refresh, ExpiresIn: s.Cfg.JWTExpiresInSec}, err
}

func writeTokens(w http.ResponseWriter, status int, t tokenPair) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, t)
}

// openSession signs u in. passwordHash is the hash the caller has just verified: if the password was reset or
// the account disabled in the meantime, no session is created.
func (s *Server) openSession(ctx context.Context, u userDTO, passwordHash string) (tokenPair, error) {
	var sessionID string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE users SET last_login_at = NOW()
			WHERE id = $1 AND password_hash = $2 AND disabled_at IS NULL`, u.ID, passwordHash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errSignedOut
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND expires_at < NOW()`, u.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO sessions (user_id, expires_at) VALUES ($1, NOW() + make_interval(secs => $2)) RETURNING id`,
			u.ID, s.Cfg.RefreshExpiresInSec).Scan(&sessionID)
	})
	if err != nil {
		return tokenPair{}, err
	}
	return s.issueTokens(u, sessionID, 1)
}

// handleRegister is closed unless ALLOW_SIGNUP=true, and a self-registered account is always a read-only
// viewer: it used to be a reviewer, which let any anonymous visitor trigger runs and approve baselines.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.AllowSignup {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "self-registration is disabled; ask an owner for an account"})
		return
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email, err1 := normalizeEmail(body.Email)
	name, err2 := normalizeName(body.Name)
	if err := errors.Join(err1, err2, checkNewPassword(body.Password)); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u := userDTO{Email: email, Name: name, Role: auth.RoleViewer}
	err = s.Pool.QueryRow(r.Context(), `
		INSERT INTO users (email, name, password_hash, role) VALUES ($1, $2, $3, $4) RETURNING id, created_at`,
		email, name, hash, u.Role).Scan(&u.ID, &u.CreatedAt)
	if err != nil {
		s.writeError(w, r, emailTaken(err), "")
		return
	}
	tokens, err := s.openSession(r.Context(), u, hash)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	writeTokens(w, http.StatusCreated, tokens)
}

func emailTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return conflict("email already registered")
	}
	return err
}

// unknownUserHash is checked when there is no account to check, so the answer takes equally long.
var unknownUserHash, _ = auth.HashPassword("no such account")

func (s *Server) findLogin(ctx context.Context, email string) (u userDTO, hash string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT id, email, name, role, created_at, password_hash FROM users
		WHERE email = $1 AND disabled_at IS NULL`, email,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &hash)
	return u, hash, err
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	refused := &userError{status: http.StatusUnauthorized, msg: "invalid email or password"}
	// Not normalizeEmail: a bootstrap owner of an earlier release may be called just "admin".
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if len(email) > 254 || len(body.Password) > maxPasswordLen {
		s.writeError(w, r, refused, "")
		return
	}
	if !s.allow(w, "login:"+email, loginAttemptsPerAccount) {
		return
	}
	u, hash, err := s.findLogin(r.Context(), email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.internalError(w, r, err)
		return
	}
	known := hash != "" // empty for an unknown or disabled account, and for an invitation not yet accepted
	if !known {
		hash = unknownUserHash
	}
	if !auth.VerifyPassword(body.Password, hash) || !known {
		s.writeError(w, r, refused, "")
		return
	}
	tokens, err := s.openSession(r.Context(), u, hash)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	writeTokens(w, http.StatusOK, tokens)
}

// handleDemoLogin signs a visitor in as one of the three seeded demo accounts. It is only routed when
// AUTO_SEED=true, so the dashboard no longer has to ship a shared demo password in its bundle and the demo
// accounts themselves have no usable password.
func (s *Server) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email, ok := demo.AccountEmail(auth.Role(body.Role))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be owner, reviewer or viewer"})
		return
	}
	u, hash, err := s.findLogin(r.Context(), email)
	if err != nil {
		s.writeError(w, r, err, "demo account is not available")
		return
	}
	tokens, err := s.openSession(r.Context(), u, hash)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	writeTokens(w, http.StatusOK, tokens)
}

// handleRefresh exchanges a refresh token for a new pair. Each refresh token works once. When an older one
// shows up again, two parties hold tokens of this session and there is no telling which one is the user, so
// the session ends for both.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RefreshToken string `json:"refreshToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RefreshToken == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "refreshToken is required"})
		return
	}
	claims, err := auth.VerifyToken(body.RefreshToken, s.Cfg.JWTSecret, "refresh", time.Now())
	if err != nil {
		s.writeError(w, r, errSignedOut, "")
		return
	}
	var u userDTO
	var generation int
	err = s.Pool.QueryRow(r.Context(), `
		UPDATE sessions s
		SET generation = s.generation + 1, rotated_at = NOW(), expires_at = NOW() + make_interval(secs => $3)
		FROM users u
		WHERE s.id = $1 AND s.generation = $2 AND s.expires_at > NOW() AND u.id = s.user_id AND u.disabled_at IS NULL
		RETURNING u.id, u.email, u.name, u.role, u.created_at, s.generation`,
		claims.Session, claims.Generation, s.Cfg.RefreshExpiresInSec,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &generation)
	if errors.Is(err, pgx.ErrNoRows) {
		u, generation, err = s.refreshWithOlderToken(r.Context(), claims)
	}
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	tokens, err := s.issueTokens(u, claims.Session, generation)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeTokens(w, http.StatusOK, tokens)
}

func (s *Server) refreshWithOlderToken(ctx context.Context, claims *auth.Claims) (u userDTO, generation int, err error) {
	var justRotated bool
	err = s.Pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.role, u.created_at, s.generation, s.rotated_at > NOW() - make_interval(secs => $2)
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1 AND s.expires_at > NOW() AND u.disabled_at IS NULL`, claims.Session, refreshGrace.Seconds(),
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &generation, &justRotated)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, 0, errSignedOut
	}
	if err != nil {
		return u, 0, err
	}
	if justRotated && claims.Generation == generation-1 {
		return u, generation, nil
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM sessions WHERE id = $1`, claims.Session); err != nil {
		return u, 0, err
	}
	slog.WarnContext(ctx, "an old refresh token was used again; the session was ended", "userId", u.ID, "sessionId", claims.Session)
	s.recordAudit(ctx, u.Email, "session.token_reused", "user", u.ID, map[string]any{"sessionId": claims.Session})
	return u, 0, errSignedOut
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Pool.Exec(r.Context(), `DELETE FROM sessions WHERE id = $1`, auth.UserFromContext(r.Context()).SessionID); err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signedOut": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": auth.UserFromContext(r.Context())})
}
