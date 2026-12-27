package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/auth"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Account management for owners. There is no mail server to rely on, so an owner passes on a one-time link and
// the user chooses the password: nobody else ever knows it. The same link resets a forgotten password.

const passwordLinkTTL = 72 * time.Hour

type userDTO struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      auth.Role `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

type accountDTO struct {
	userDTO
	// Status is active, invited (no password chosen yet) or disabled.
	Status      string     `json:"status"`
	LastLoginAt *time.Time `json:"lastLoginAt"`
}

const accountSelectSQL = `
	SELECT id, email, name, role, created_at, last_login_at,
	       CASE WHEN disabled_at IS NOT NULL THEN 'disabled' WHEN password_hash = '' THEN 'invited' ELSE 'active' END
	FROM users`

func scanAccount(row pgx.CollectableRow) (accountDTO, error) {
	var a accountDTO
	err := row.Scan(&a.ID, &a.Email, &a.Name, &a.Role, &a.CreatedAt, &a.LastLoginAt, &a.Status)
	return a, err
}

func getAccount(ctx context.Context, tx pgx.Tx, userID string) (accountDTO, error) {
	rows, err := tx.Query(ctx, accountSelectSQL+` WHERE id = $1 FOR UPDATE`, userID)
	if err != nil {
		return accountDTO{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanAccount)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Pool.Query(r.Context(), accountSelectSQL+` ORDER BY created_at, email`)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	users, err := pgx.CollectRows(rows, scanAccount)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

// lockOwners locks every active owner, always in the same order, and returns their ids. Owners who act on each
// other at the same moment therefore take turns, and one who has just lost the role is refused.
func lockOwners(ctx context.Context, tx pgx.Tx, actorID string) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT id::text FROM users
		WHERE role = 'owner' AND disabled_at IS NULL AND password_hash <> '' ORDER BY id FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	owners, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err == nil && !slices.Contains(owners, actorID) {
		err = forbidden("requires owner role or higher")
	}
	return owners, err
}

type passwordLink struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func createPasswordLink(ctx context.Context, tx pgx.Tx, userID string) (passwordLink, error) {
	token, err := newToken("swpw_")
	if err != nil {
		return passwordLink{}, err
	}
	link := passwordLink{Token: token}
	err = tx.QueryRow(ctx, `
		INSERT INTO password_links (user_id, token_hash, expires_at) VALUES ($1, $2, NOW() + make_interval(secs => $3))
		ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash, expires_at = EXCLUDED.expires_at
		RETURNING expires_at`, userID, hashToken(token), passwordLinkTTL.Seconds()).Scan(&link.ExpiresAt)
	return link, err
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string    `json:"email"`
		Name  string    `json:"name"`
		Role  auth.Role `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	email, err1 := normalizeEmail(body.Email)
	name, err2 := normalizeName(body.Name)
	err := errors.Join(err1, err2)
	if err == nil && !auth.IsValidRole(body.Role) {
		err = badRequest("role must be viewer, reviewer, admin or owner")
	}
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	actor := auth.UserFromContext(r.Context())
	var account accountDTO
	var link passwordLink
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		if _, err := lockOwners(r.Context(), tx, actor.ID); err != nil {
			return err
		}
		var id string
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO users (email, name, password_hash, role) VALUES ($1, $2, '', $3) RETURNING id`,
			email, name, body.Role).Scan(&id); err != nil {
			return emailTaken(err)
		}
		var err error
		if link, err = createPasswordLink(r.Context(), tx, id); err != nil {
			return err
		}
		if account, err = getAccount(r.Context(), tx, id); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, actor.Email, "user.invited", "user", id, map[string]any{"email": email, "role": body.Role})
	})
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"user": account, "passwordLink": link})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid user id"})
		return
	}
	var body struct {
		Role     *auth.Role `json:"role"`
		Disabled *bool      `json:"disabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	if body.Role != nil && !auth.IsValidRole(*body.Role) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be viewer, reviewer, admin or owner"})
		return
	}
	actor := auth.UserFromContext(r.Context())
	var after accountDTO
	err := pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		ctx := r.Context()
		owners, err := lockOwners(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		before, err := getAccount(ctx, tx, id)
		if err != nil {
			return err
		}
		role, disabled := before.Role, before.Status == "disabled"
		if body.Role != nil {
			role = *body.Role
		}
		if body.Disabled != nil {
			disabled = *body.Disabled
		}
		if (role != auth.RoleOwner || disabled) && slices.Equal(owners, []string{before.ID}) {
			return conflict("this is the last active owner; make somebody else an owner first")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE users SET role = $2, disabled_at = CASE WHEN $3 THEN COALESCE(disabled_at, NOW()) END WHERE id = $1`,
			id, role, disabled); err != nil {
			return err
		}
		if disabled {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM password_links WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		if after, err = getAccount(ctx, tx, id); err != nil {
			return err
		}
		return insertAudit(ctx, tx, actor.Email, "user.updated", "user", id, map[string]any{
			"email": after.Email,
			"from":  map[string]any{"role": before.Role, "status": before.Status},
			"to":    map[string]any{"role": after.Role, "status": after.Status},
		})
	})
	if err != nil {
		s.writeError(w, r, err, "user not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": after})
}

func (s *Server) handleCreatePasswordLink(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := uuid.Parse(id); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid user id"})
		return
	}
	actor := auth.UserFromContext(r.Context())
	var link passwordLink
	err := pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		if _, err := lockOwners(r.Context(), tx, actor.ID); err != nil {
			return err
		}
		account, err := getAccount(r.Context(), tx, id)
		if err != nil {
			return err
		}
		if account.Status == "disabled" {
			return conflict("this account is disabled")
		}
		if link, err = createPasswordLink(r.Context(), tx, id); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, actor.Email, "user.password_link_created", "user", id, map[string]any{"email": account.Email})
	})
	if err != nil {
		s.writeError(w, r, err, "user not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{"passwordLink": link})
}

// handleSetPassword redeems a one-time link, ends every session of the account and signs the user in.
func (s *Server) handleSetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	if err := checkNewPassword(body.Password); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var u userDTO
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		// The user row is locked first, as everywhere else, then the link is consumed.
		err := tx.QueryRow(r.Context(), `
			UPDATE users u SET password_hash = $2
			FROM password_links l
			WHERE l.token_hash = $1 AND l.expires_at > NOW() AND u.id = l.user_id AND u.disabled_at IS NULL
			RETURNING u.id, u.email, u.name, u.role, u.created_at`, hashToken(body.Token), hash,
		).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return badRequest("this link is invalid, already used or expired; ask an owner for a new one")
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `DELETE FROM password_links WHERE token_hash = $1`, hashToken(body.Token))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Somebody else redeemed it while this request waited for the row lock.
			return badRequest("this link is invalid, already used or expired; ask an owner for a new one")
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, u.Email, "user.password_set", "user", u.ID, nil)
	})
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	tokens, err := s.openSession(r.Context(), u, hash)
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	writeTokens(w, http.StatusOK, tokens)
}

// handleChangePassword replaces the caller's own password and signs out their other browsers.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON payload"})
		return
	}
	if err := checkNewPassword(body.NewPassword); err != nil {
		s.writeError(w, r, err, "")
		return
	}
	u := auth.UserFromContext(r.Context())
	var current string
	if err := s.Pool.QueryRow(r.Context(), `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&current); err != nil {
		s.internalError(w, r, err)
		return
	}
	wrong := forbidden("the current password is not correct")
	if len(body.CurrentPassword) > maxPasswordLen || !auth.VerifyPassword(body.CurrentPassword, current) {
		s.writeError(w, r, wrong, "")
		return
	}
	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	err = pgx.BeginFunc(r.Context(), s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE users SET password_hash = $3 WHERE id = $1 AND password_hash = $2`, u.ID, current, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return wrong // it was changed by another request a moment ago
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, u.ID, u.SessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM password_links WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		return insertAudit(r.Context(), tx, u.Email, "user.password_changed", "user", u.ID, nil)
	})
	if err != nil {
		s.writeError(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": true})
}
