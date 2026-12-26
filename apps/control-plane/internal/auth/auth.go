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

type Claims struct {
	Sub   string `json:"sub"`
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  Role   `json:"role"`
	Type  string `json:"type"` // access | refresh
	Iat   int64  `json:"iat"`
	Exp   int64  `json:"exp"`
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
	return &c, nil
}

type ctxKey string

const userCtxKey ctxKey = "specwatch_auth_user"

func WithUser(ctx context.Context, c *Claims) context.Context {
	return context.WithValue(ctx, userCtxKey, c)
}

func UserFromContext(ctx context.Context) *Claims {
	if v, ok := ctx.Value(userCtxKey).(*Claims); ok {
		return v
	}
	return nil
}

func extractBearer(r *http.Request, allowQuery bool) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	if allowQuery {
		if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
			return q
		}
	}
	return ""
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// RequireAuth accepts the access token from the Authorization header only.
func RequireAuth(jwtSecret string) func(http.Handler) http.Handler {
	return requireAuth(jwtSecret, false)
}

// RequireAuthAllowQueryToken additionally accepts ?token=. It exists for the SSE endpoint alone, because
// EventSource cannot set headers; on every other route a token in the URL would leak into access logs.
func RequireAuthAllowQueryToken(jwtSecret string) func(http.Handler) http.Handler {
	return requireAuth(jwtSecret, true)
}

func requireAuth(jwtSecret string, allowQuery bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := extractBearer(r, allowQuery)
			if tok == "" {
				writeAuthError(w, http.StatusUnauthorized, "missing authorization token")
				return
			}
			claims, err := VerifyToken(tok, jwtSecret, "access", time.Now())
			if err != nil {
				writeAuthError(w, http.StatusUnauthorized, "invalid or expired token")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), claims)))
		})
	}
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
