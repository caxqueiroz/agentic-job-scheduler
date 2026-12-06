package sso

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// GoogleIssuerURL is the standard Google OpenID Connect issuer.
	GoogleIssuerURL = "https://accounts.google.com"

	defaultOIDCTimeout = 10 * time.Second
	discoveryCacheTTL  = time.Hour
	jwksCacheTTL       = time.Hour
	clockSkew          = 30 * time.Second
	maxOIDCBodyBytes   = 1 << 20 // 1 MiB
)

// Domain/verification errors returned by VerifyIDToken so callers can surface
// safe, non-leaky error codes to the browser.
var (
	ErrDomainNotAllowed  = errors.New("hosted domain is not allowed")
	ErrEmailNotVerified  = errors.New("email is not verified")
	ErrTokenVerification = errors.New("id token verification failed")
)

// Identity is the verified identity extracted from an OIDC ID token.
type Identity struct {
	Provider     string
	Subject      string
	Email        string
	DisplayName  string
	HostedDomain string
}

// OIDCConfig configures one OIDC identity provider.
type OIDCConfig struct {
	ID             string
	DisplayName    string
	IssuerURL      string
	ClientID       string
	ClientSecret   string
	RedirectURL    string
	AllowedDomains []string
	RequireHD      bool
	HTTPClient     *http.Client
	Now            func() time.Time
}

type discoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// OIDCProvider talks to a standard OpenID Connect provider (Google first)
// using discovery, PKCE code exchange, and RS256/ES256 JWKS verification.
type OIDCProvider struct {
	id             string
	displayName    string
	issuerURL      string
	clientID       string
	clientSecret   string
	redirectURL    string
	allowedDomains []string
	requireHD      bool
	http           *http.Client
	now            func() time.Time

	mu           sync.Mutex
	discovery    *discoveryDoc
	discoveryExp time.Time
	keys         map[string]crypto.PublicKey
	keysExp      time.Time
}

// NewOIDCProvider constructs and validates an OIDCProvider.
func NewOIDCProvider(cfg OIDCConfig) (*OIDCProvider, error) {
	if cfg.ID == "" || cfg.DisplayName == "" {
		return nil, errors.New("oidc provider id and display name are required")
	}
	issuer := strings.TrimRight(strings.TrimSpace(cfg.IssuerURL), "/")
	if issuer == "" {
		return nil, errors.New("oidc issuer URL is required")
	}
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("oidc client ID and client secret are required")
	}
	if cfg.RedirectURL == "" {
		return nil, errors.New("oidc redirect URL is required")
	}
	domains := make([]string, 0, len(cfg.AllowedDomains))
	for _, d := range cfg.AllowedDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" && !slices.Contains(domains, d) {
			domains = append(domains, d)
		}
	}
	if cfg.RequireHD && len(domains) == 0 {
		return nil, errors.New("at least one allowed hosted domain is required")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultOIDCTimeout}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &OIDCProvider{
		id:             cfg.ID,
		displayName:    cfg.DisplayName,
		issuerURL:      issuer,
		clientID:       cfg.ClientID,
		clientSecret:   cfg.ClientSecret,
		redirectURL:    cfg.RedirectURL,
		allowedDomains: domains,
		requireHD:      cfg.RequireHD,
		http:           hc,
		now:            now,
	}, nil
}

// ID returns the provider identifier (e.g. "google").
func (p *OIDCProvider) ID() string { return p.id }

// DisplayName returns the human-readable provider label (e.g. "Google").
func (p *OIDCProvider) DisplayName() string { return p.displayName }

// Close releases idle HTTP connections opened by the provider.
func (p *OIDCProvider) Close() {
	if p.http != nil {
		p.http.CloseIdleConnections()
	}
}

// AuthCodeURL constructs the OIDC authorization redirect URL with PKCE S256
// and nonce.
func (p *OIDCProvider) AuthCodeURL(ctx context.Context, state, nonce, codeChallenge string) (string, error) {
	doc, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", fmt.Errorf("parse authorization endpoint: %w", err)
	}
	q := u.Query()
	q.Set("client_id", p.clientID)
	q.Set("redirect_uri", p.redirectURL)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	if len(p.allowedDomains) == 1 {
		q.Set("hd", p.allowedDomains[0])
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ExchangeAndVerify exchanges an authorization code + PKCE verifier at the
// provider's token endpoint and verifies the returned ID token.
func (p *OIDCProvider) ExchangeAndVerify(ctx context.Context, code, codeVerifier, expectedNonce string) (Identity, error) {
	doc, err := p.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {p.redirectURL},
		"client_id":     {p.clientID},
		"client_secret": {p.clientSecret},
		"code_verifier": {codeVerifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Identity{}, fmt.Errorf("build token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := p.http.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("oidc token exchange: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxOIDCBodyBytes))
		return Identity{}, fmt.Errorf("oidc token exchange failed with status %d", resp.StatusCode)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCBodyBytes)).Decode(&tok); err != nil {
		return Identity{}, fmt.Errorf("decode token response: %w", err)
	}
	if tok.IDToken == "" {
		return Identity{}, fmt.Errorf("%w: missing id_token", ErrTokenVerification)
	}
	return p.VerifyIDToken(ctx, tok.IDToken, expectedNonce)
}

// VerifyIDToken validates the JWT signature against the provider's JWKS and
// checks iss, aud, azp, exp, nbf, nonce, email_verified, and Google hd.
func (p *OIDCProvider) VerifyIDToken(ctx context.Context, rawJWT, expectedNonce string) (Identity, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return Identity{}, fmt.Errorf("%w: malformed jwt", ErrTokenVerification)
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode header", ErrTokenVerification)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return Identity{}, fmt.Errorf("%w: parse header", ErrTokenVerification)
	}
	if hdr.Alg != "RS256" && hdr.Alg != "ES256" {
		return Identity{}, fmt.Errorf("%w: unsupported alg %q", ErrTokenVerification, hdr.Alg)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode signature", ErrTokenVerification)
	}
	key, err := p.lookupKey(ctx, hdr.Kid, false)
	if err != nil {
		key, err = p.lookupKey(ctx, hdr.Kid, true)
		if err != nil {
			return Identity{}, fmt.Errorf("%w: key lookup: %w", ErrTokenVerification, err)
		}
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if err := verifySignature(hdr.Alg, key, signingInput, sig); err != nil {
		return Identity{}, fmt.Errorf("%w: %w", ErrTokenVerification, err)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Identity{}, fmt.Errorf("%w: decode payload", ErrTokenVerification)
	}
	var claims struct {
		Iss           string          `json:"iss"`
		Sub           string          `json:"sub"`
		Aud           json.RawMessage `json:"aud"`
		Azp           string          `json:"azp"`
		Exp           int64           `json:"exp"`
		Nbf           int64           `json:"nbf"`
		Iat           int64           `json:"iat"`
		Nonce         string          `json:"nonce"`
		Email         string          `json:"email"`
		EmailVerified bool            `json:"email_verified"`
		Name          string          `json:"name"`
		HD            string          `json:"hd"`
	}
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Identity{}, fmt.Errorf("%w: parse claims", ErrTokenVerification)
	}

	if strings.TrimRight(claims.Iss, "/") != p.issuerURL {
		return Identity{}, fmt.Errorf("%w: issuer mismatch", ErrTokenVerification)
	}
	if !audienceMatches(claims.Aud, p.clientID, claims.Azp) {
		return Identity{}, fmt.Errorf("%w: audience mismatch", ErrTokenVerification)
	}
	now := p.now()
	if claims.Exp == 0 || now.After(time.Unix(claims.Exp, 0).Add(clockSkew)) {
		return Identity{}, fmt.Errorf("%w: token expired", ErrTokenVerification)
	}
	if claims.Nbf != 0 && now.Add(clockSkew).Before(time.Unix(claims.Nbf, 0)) {
		return Identity{}, fmt.Errorf("%w: token not yet valid", ErrTokenVerification)
	}
	if claims.Iat != 0 && time.Unix(claims.Iat, 0).After(now.Add(5*time.Minute)) {
		return Identity{}, fmt.Errorf("%w: token issued in the future", ErrTokenVerification)
	}
	if expectedNonce == "" || subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(expectedNonce)) != 1 {
		return Identity{}, fmt.Errorf("%w: nonce mismatch", ErrTokenVerification)
	}
	if strings.TrimSpace(claims.Sub) == "" {
		return Identity{}, fmt.Errorf("%w: missing subject", ErrTokenVerification)
	}
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if email == "" || !claims.EmailVerified {
		return Identity{}, ErrEmailNotVerified
	}
	hd := strings.ToLower(strings.TrimSpace(claims.HD))
	if p.requireHD || len(p.allowedDomains) > 0 {
		if hd == "" || !slices.Contains(p.allowedDomains, hd) {
			return Identity{}, ErrDomainNotAllowed
		}
		// Defense in depth: ensure the email's domain also belongs to the allowlist.
		_, emailDomain, ok := strings.Cut(email, "@")
		if !ok || !slices.Contains(p.allowedDomains, emailDomain) {
			return Identity{}, ErrDomainNotAllowed
		}
	}
	name := strings.TrimSpace(claims.Name)
	if name == "" {
		name = email
	}
	return Identity{
		Provider:     p.id,
		Subject:      claims.Sub,
		Email:        email,
		DisplayName:  name,
		HostedDomain: hd,
	}, nil
}

func (p *OIDCProvider) discover(ctx context.Context) (discoveryDoc, error) {
	p.mu.Lock()
	if p.discovery != nil && p.now().Before(p.discoveryExp) {
		doc := *p.discovery
		p.mu.Unlock()
		return doc, nil
	}
	p.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.issuerURL+"/.well-known/openid-configuration", nil)
	if err != nil {
		return discoveryDoc{}, fmt.Errorf("build discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return discoveryDoc{}, fmt.Errorf("fetch oidc discovery: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxOIDCBodyBytes))
		return discoveryDoc{}, fmt.Errorf("oidc discovery returned status %d", resp.StatusCode)
	}
	var doc discoveryDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCBodyBytes)).Decode(&doc); err != nil {
		return discoveryDoc{}, fmt.Errorf("decode oidc discovery: %w", err)
	}
	if strings.TrimRight(doc.Issuer, "/") != p.issuerURL {
		return discoveryDoc{}, errors.New("oidc discovery issuer does not match configured issuer")
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return discoveryDoc{}, errors.New("oidc discovery missing required endpoints")
	}

	p.mu.Lock()
	p.discovery = &doc
	p.discoveryExp = p.now().Add(discoveryCacheTTL)
	p.mu.Unlock()
	return doc, nil
}

func (p *OIDCProvider) lookupKey(ctx context.Context, kid string, forceRefresh bool) (crypto.PublicKey, error) {
	p.mu.Lock()
	if !forceRefresh && p.keys != nil && p.now().Before(p.keysExp) {
		if k, ok := selectKey(p.keys, kid); ok {
			p.mu.Unlock()
			return k, nil
		}
	}
	p.mu.Unlock()

	doc, err := p.discover(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.JWKSURI, nil)
	if err != nil {
		return nil, fmt.Errorf("build jwks request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxOIDCBodyBytes))
		return nil, fmt.Errorf("jwks returned status %d", resp.StatusCode)
	}
	var set struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOIDCBodyBytes)).Decode(&set); err != nil {
		return nil, fmt.Errorf("decode jwks: %w", err)
	}
	parsed := make(map[string]crypto.PublicKey, len(set.Keys))
	for _, jk := range set.Keys {
		if jk.Use != "" && jk.Use != "sig" {
			continue
		}
		pub, err := parseJWK(jk)
		if err != nil {
			continue
		}
		parsed[jk.Kid] = pub
	}

	p.mu.Lock()
	p.keys = parsed
	p.keysExp = p.now().Add(jwksCacheTTL)
	p.mu.Unlock()

	if k, ok := selectKey(parsed, kid); ok {
		return k, nil
	}
	return nil, fmt.Errorf("signing key %q not found", kid)
}

func selectKey(keys map[string]crypto.PublicKey, kid string) (crypto.PublicKey, bool) {
	if kid != "" {
		k, ok := keys[kid]
		return k, ok
	}
	if len(keys) == 1 {
		for _, k := range keys {
			return k, true
		}
	}
	return nil, false
}

func parseJWK(jk jwkKey) (crypto.PublicKey, error) {
	switch jk.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(jk.N)
		if err != nil {
			return nil, err
		}
		eb, err := base64.RawURLEncoding.DecodeString(jk.E)
		if err != nil {
			return nil, err
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		if e < 3 {
			return nil, errors.New("invalid rsa exponent")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
	case "EC":
		if jk.Crv != "P-256" {
			return nil, errors.New("unsupported ec curve")
		}
		xb, err := base64.RawURLEncoding.DecodeString(jk.X)
		if err != nil || len(xb) > 32 {
			return nil, errors.New("invalid ec x coordinate")
		}
		yb, err := base64.RawURLEncoding.DecodeString(jk.Y)
		if err != nil || len(yb) > 32 {
			return nil, errors.New("invalid ec y coordinate")
		}
		uncompressed := make([]byte, 65)
		uncompressed[0] = 0x04
		copy(uncompressed[1+32-len(xb):33], xb)
		copy(uncompressed[33+32-len(yb):65], yb)
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), uncompressed)
	default:
		return nil, errors.New("unsupported jwk type")
	}
}

func verifySignature(alg string, key crypto.PublicKey, signingInput, sig []byte) error {
	digest := sha256.Sum256(signingInput)
	switch alg {
	case "RS256":
		pub, ok := key.(*rsa.PublicKey)
		if !ok {
			return errors.New("key is not RSA")
		}
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig)
	case "ES256":
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("key is not ECDSA")
		}
		if len(sig) != 64 {
			return errors.New("invalid ES256 signature length")
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		if !ecdsa.Verify(pub, digest[:], r, s) {
			return errors.New("invalid ECDSA signature")
		}
		return nil
	default:
		return fmt.Errorf("unsupported algorithm %q", alg)
	}
}

func audienceMatches(raw json.RawMessage, clientID, azp string) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == clientID
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		if !slices.Contains(list, clientID) {
			return false
		}
		if len(list) > 1 && azp != clientID {
			return false
		}
		return true
	}
	return false
}
