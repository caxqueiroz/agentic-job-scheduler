package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const (
	// SessionPrefix starts every browser session cookie value.
	SessionPrefix = "ajs_sess_"
	// CSRFHeader is required on cookie-authenticated logout and accepted as
	// CSRF proof on cookie-authenticated Connect-RPC calls.
	CSRFHeader = "X-AJS-CSRF"
)

const sessionSecretBytes = 32

// ErrSessionNotFound is returned by a SessionStore for an unknown, expired,
// revoked, or disabled-user session.
var ErrSessionNotFound = errors.New("session not found")

// SessionStore resolves browser session cookies to principals.
type SessionStore interface {
	LookupSession(ctx context.Context, hash []byte) (Principal, error)
	TouchSession(ctx context.Context, p Principal) error
}

// SessionCookieName returns the cookie name for browser sessions. HTTPS
// deployments use the __Host- prefix to prevent sibling-subdomain cookie tossing.
func SessionCookieName(secure bool) string {
	if secure {
		return "__Host-ajs_session"
	}
	return "ajs_session"
}

// NewSessionToken returns a new random 256-bit session secret and its SHA-256
// hash. Store only the hash.
func NewSessionToken() (secret string, hash []byte, err error) {
	b := make([]byte, sessionSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("read random bytes: %w", err)
	}
	secret = SessionPrefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, HashSession(secret), nil
}

// HashSession returns the SHA-256 digest of a session secret.
func HashSession(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// ParseSessionToken validates the shape of a session cookie value.
func ParseSessionToken(val string) (string, error) {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, SessionPrefix) {
		return "", ErrMalformedToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(val, SessionPrefix))
	if err != nil || len(raw) != sessionSecretBytes {
		return "", ErrMalformedToken
	}
	return val, nil
}

// ExtractSessionCookie extracts the named session cookie from an HTTP Cookie
// header. It returns ("", false) when absent.
func ExtractSessionCookie(cookieHeader, name string) (string, bool) {
	if cookieHeader == "" || name == "" {
		return "", false
	}
	req := http.Request{Header: http.Header{"Cookie": {cookieHeader}}}
	c, err := req.Cookie(name)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}
