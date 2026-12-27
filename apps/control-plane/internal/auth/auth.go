package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"
)

type Role string

const (
	RoleViewer   Role = "viewer"
	RoleReviewer Role = "reviewer"
	RoleAdmin    Role = "admin"
	RoleOwner    Role = "owner"
)

var roleWeight = map[Role]int{
	RoleViewer:   1,
	RoleReviewer: 2,
	RoleAdmin:    3,
	RoleOwner:    4,
}

func IsValidRole(r Role) bool {
	_, ok := roleWeight[r]
	return ok
}

func HasRole(actual, minRequired Role) bool {
	return roleWeight[actual] > 0 && roleWeight[actual] >= roleWeight[minRequired]
}

func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt:%s:%s", hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func VerifyPassword(password, stored string) bool {
	parts := strings.Split(stored, ":")
	if len(parts) != 3 || parts[0] != "scrypt" {
		return false
	}
	salt, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}
	expected, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	dk, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(dk, expected) == 1
}

// Claims identify a session, not a user: who that is and what they may do is read from the database on every
// request, so a token never carries an outdated role.
type Claims struct {
	Session    string `json:"sid"`
	Generation int    `json:"gen,omitempty"` // refresh tokens only: how often the session had been refreshed
	Type       string `json:"type"`          // access | refresh
	Iat        int64  `json:"iat"`
	Exp        int64  `json:"exp"`
}

// User is the signed-in account a request acts for.
type User struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	Role      Role   `json:"role"`
	SessionID string `json:"-"`
}

func SignToken(claims Claims, secret string, ttlSec int, now time.Time) (string, error) {
	if secret == "" {
		return "", fmt.Errorf("jwt secret is empty")
	}
	headerB, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	claims.Iat = now.Unix()
	claims.Exp = now.Unix() + int64(ttlSec)
	payloadB, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	hEnc := base64.RawURLEncoding.EncodeToString(headerB)
	pEnc := base64.RawURLEncoding.EncodeToString(payloadB)
	signingInput := hEnc + "." + pEnc

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))
	sigEnc := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sigEnc, nil
}

func VerifyToken(token, secret, expectedType string, now time.Time) (*Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("malformed token")
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expectedSig), []byte(parts[2])) {
		return nil, fmt.Errorf("invalid signature")
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid payload encoding")
	}
	var c Claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("invalid claims JSON")
	}
	if expectedType != "" && c.Type != expectedType {
		return nil, fmt.Errorf("wrong token type")
	}
	if now.Unix() >= c.Exp {
		return nil, fmt.Errorf("token expired")
	}
	if c.Session == "" {
		return nil, fmt.Errorf("token of an earlier release, without a session")
	}
	return &c, nil
}

type ctxKey string

const userCtxKey ctxKey = "specwatch_auth_user"

func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, userCtxKey, u)
}

func UserFromContext(ctx context.Context) *User {
	if v, ok := ctx.Value(userCtxKey).(*User); ok {
		return v
	}
	return nil
}

// BearerToken reads the Authorization header. A token in the URL is never accepted: it would end up in access
// logs and in the browser history.
func BearerToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func RequireRole(minRole Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u := UserFromContext(r.Context())
			if u == nil {
				writeAuthError(w, http.StatusUnauthorized, "authentication required")
				return
			}
			if !HasRole(u.Role, minRole) {
				writeAuthError(w, http.StatusForbidden, fmt.Sprintf("requires %s role or higher", minRole))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RequireWorkerToken(expected string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if expected == "" {
				// Fail closed: an unset token must never mean "no authentication".
				writeAuthError(w, http.StatusServiceUnavailable, "worker token is not configured")
				return
			}
			provided := strings.TrimSpace(r.Header.Get("X-Worker-Token"))
			if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
				writeAuthError(w, http.StatusUnauthorized, "invalid worker token")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
