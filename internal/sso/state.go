// Package sso implements OIDC single sign-on (Google first) using the
// Backend-for-Frontend pattern with PKCE, nonce, and HttpOnly cookies.
package sso

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

const (
	// StateTTL bounds how long an OIDC authorization redirect may take.
	StateTTL = 5 * time.Minute
	stateAAD = "ajs.oidc.state.v1"
)

// StateCookieName returns the cookie name holding the sealed OIDC state.
func StateCookieName(secure bool) string {
	if secure {
		return "__Host-ajs_oidc_state"
	}
	return "ajs_oidc_state"
}

// authState is sealed into the short-lived state cookie across the IdP redirect.
type authState struct {
	Provider     string `json:"p"`
	State        string `json:"s"`
	Nonce        string `json:"n"`
	CodeVerifier string `json:"v"`
	Next         string `json:"next"`
	ExpiresUnix  int64  `json:"exp"`
}

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewPKCE returns a 43-character S256 PKCE verifier and its challenge.
func NewPKCE() (verifier, challenge string, err error) {
	verifier, err = randomURLToken(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func sealState(box *secretbox.Box, s authState) (string, error) {
	if box == nil {
		return "", errors.New("secret key is required for OIDC state")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("marshal oidc state: %w", err)
	}
	sealed := box.Seal(raw, []byte(stateAAD))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func openState(box *secretbox.Box, cookieVal string, now time.Time) (authState, error) {
	if box == nil {
		return authState{}, errors.New("secret key is required for OIDC state")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(cookieVal)
	if err != nil {
		return authState{}, errors.New("malformed state cookie")
	}
	raw, err := box.Open(sealed, []byte(stateAAD))
	if err != nil {
		return authState{}, errors.New("invalid state cookie")
	}
	var s authState
	if err := json.Unmarshal(raw, &s); err != nil {
		return authState{}, errors.New("corrupt state cookie")
	}
	if now.Unix() > s.ExpiresUnix {
		return authState{}, errors.New("state cookie expired")
	}
	return s, nil
}

// SanitizeNext accepts only relative application paths so the login redirect
// cannot be abused as an open redirect.
func SanitizeNext(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.ContainsAny(raw, "\r\n\\") {
		return "/"
	}
	return raw
}
