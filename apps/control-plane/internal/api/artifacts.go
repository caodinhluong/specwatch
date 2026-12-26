package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/caodinhluong/specwatch/control-plane/internal/storage"
	"github.com/go-chi/chi/v5"
)

// Screenshots may show real data from the application under test, so they are not public. <img> tags cannot
// send an Authorization header, so authenticated API responses carry short-lived signed URLs instead:
//
//	/v1/artifacts/<key>?exp=<unix seconds>&sig=<hex HMAC-SHA256(key "\n" exp)>
//
// The signing key is derived from JWT_SECRET, so rotating that secret also invalidates every issued URL.

var artifactKeyRe = regexp.MustCompile(`^(runs|baselines)/[A-Za-z0-9._/-]+$`)

func validArtifactKey(key string) bool {
	return artifactKeyRe.MatchString(key) && !strings.Contains(key, "..") && !strings.Contains(key, "//")
}

func (s *Server) artifactSigningKey() []byte {
	mac := hmac.New(sha256.New, []byte(s.Cfg.JWTSecret))
	mac.Write([]byte("specwatch/artifact-url/v1"))
	return mac.Sum(nil)
}

func (s *Server) artifactSignature(key string, exp int64) string {
	mac := hmac.New(sha256.New, s.artifactSigningKey())
	mac.Write([]byte(key))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) artifactTTL() int64 {
	if s.Cfg.ArtifactURLTTLSec > 0 {
		return int64(s.Cfg.ArtifactURLTTLSec)
	}
	return 300
}

// signArtifactURL returns a relative URL valid for between one and two TTL windows. Expiry is aligned to a
// window boundary so repeated API polls return the same URL and the browser can reuse its cached image.
func (s *Server) signArtifactURL(key string, now time.Time) string {
	if !validArtifactKey(key) {
		return ""
	}
	ttl := s.artifactTTL()
	exp := (now.Unix()/ttl + 2) * ttl

	segments := strings.Split(key, "/")
	for i, seg := range segments {
		segments[i] = url.PathEscape(seg)
	}
	return "/v1/artifacts/" + strings.Join(segments, "/") +
		"?exp=" + strconv.FormatInt(exp, 10) + "&sig=" + s.artifactSignature(key, exp)
}

func (s *Server) handleServeArtifact(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimPrefix(chi.URLParam(r, "*"), "/")
	if !validArtifactKey(key) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid artifact key"})
		return
	}

	exp, err := strconv.ParseInt(r.URL.Query().Get("exp"), 10, 64)
	sig := r.URL.Query().Get("sig")
	if err != nil || sig == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "signed artifact URL required"})
		return
	}
	if !hmac.Equal([]byte(s.artifactSignature(key, exp)), []byte(sig)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid artifact signature"})
		return
	}
	remaining := exp - time.Now().Unix()
	if remaining <= 0 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "artifact URL expired"})
		return
	}

	data, contentType, err := s.Store.GetBytes(r.Context(), key)
	if err != nil {
		if storage.IsNotFound(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact not found"})
			return
		}
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age="+strconv.FormatInt(remaining, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
