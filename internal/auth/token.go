// Package auth authenticates API requests with bearer tokens and enforces
// scopes per method.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// TokenPrefix starts every API token.
const TokenPrefix = "ajs_"

const secretBytes = 32

// ErrMalformedToken reports a bearer value that cannot be an API token.
var ErrMalformedToken = errors.New("malformed token")

// NewToken returns a new random token and its hash. Store only the hash.
func NewToken() (secret string, hash []byte, err error) {
	b := make([]byte, secretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("read random bytes: %w", err)
	}
	secret = TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, HashToken(secret), nil
}

// HashToken returns the SHA-256 of a token. Tokens hold 256 random bits, so
// a fast hash is enough and allows an indexed lookup.
func HashToken(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// ParseBearer extracts the token from an Authorization header value and
// checks its shape.
func ParseBearer(header string) (string, error) {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", ErrMalformedToken
	}
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, TokenPrefix) {
		return "", ErrMalformedToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, TokenPrefix))
	if err != nil || len(raw) != secretBytes {
		return "", ErrMalformedToken
	}
	return token, nil
}
