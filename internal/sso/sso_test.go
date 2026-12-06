package sso_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/fga"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/sso"
)

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	res := rec.Result()
	res.Request = req
	return res, nil
}

type fakeIDP struct {
	issuer string
	key    *rsa.PrivateKey
	kid    string

	mu            sync.Mutex
	nextClaims    map[string]any
	nextAlg       string
	lastChallenge string
}

func newFakeIDP(t *testing.T, issuer string) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return &fakeIDP{issuer: issuer, key: key, kid: "test-key-1", nextAlg: "RS256"}
}

func (f *fakeIDP) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 f.issuer,
			"authorization_endpoint": f.issuer + "/authorize",
			"token_endpoint":         f.issuer + "/token",
			"jwks_uri":               f.issuer + "/jwks",
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		pub := f.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "RSA",
				"kid": f.kid,
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		expectedChallenge := f.lastChallenge
		claims := map[string]any{}
		for k, v := range f.nextClaims {
			claims[k] = v
		}
		alg := f.nextAlg
		f.mu.Unlock()

		// Verify PKCE S256 verifier matches the challenge from /authorize.
		if expectedChallenge != "" {
			sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			got := base64.RawURLEncoding.EncodeToString(sum[:])
			if got != expectedChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
		}

		jwt := f.signJWT(alg, claims)
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": jwt})
	})
	return mux
}

func (f *fakeIDP) signJWT(alg string, claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]string{"alg": alg, "kid": f.kid, "typ": "JWT"})
	pay, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
	if alg == "none" {
		return input + "."
	}
	sum := sha256.Sum256([]byte(input))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type memStore struct {
	mu           sync.Mutex
	usersByID    map[uuid.UUID]sso.UserRecord
	identities   map[string]uuid.UUID // provider|sub -> userID
	emails       map[string]uuid.UUID // lower(email) -> userID
	namespaces   map[string]sso.NamespaceRecord
	sessions     map[string]storedSession
	revokedCount int
}

type storedSession struct {
	id         uuid.UUID
	userID     uuid.UUID
	nsID       *uuid.UUID
	createdAt  time.Time
	lastUsedAt time.Time
	expiresAt  time.Time
	revoked    bool
}

func newMemStore() *memStore {
	return &memStore{
		usersByID:  map[uuid.UUID]sso.UserRecord{},
		identities: map[string]uuid.UUID{},
		emails:     map[string]uuid.UUID{},
		namespaces: map[string]sso.NamespaceRecord{},
		sessions:   map[string]storedSession{},
	}
}

func (m *memStore) UpsertSSOUser(_ context.Context, id sso.Identity) (sso.UserRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := id.Provider + "|" + id.Subject
	if uid, ok := m.identities[key]; ok {
		u := m.usersByID[uid]
		u.Email = id.Email
		u.DisplayName = id.DisplayName
		m.usersByID[uid] = u
		return u, nil
	}
	lowerEmail := strings.ToLower(id.Email)
	if _, exists := m.emails[lowerEmail]; exists {
		return sso.UserRecord{}, sso.ErrEmailConflict
	}
	u := sso.UserRecord{ID: uuid.New(), Email: id.Email, DisplayName: id.DisplayName}
	m.usersByID[u.ID] = u
	m.identities[key] = u.ID
	m.emails[lowerEmail] = u.ID
	return u, nil
}

func (m *memStore) MarkUserProvisioned(_ context.Context, userID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.usersByID[userID]
	u.Provisioned = true
	m.usersByID[userID] = u
	return nil
}

func (m *memStore) EnsureNamespace(_ context.Context, name string) (sso.NamespaceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ns, ok := m.namespaces[name]; ok {
		return ns, nil
	}
	ns := sso.NamespaceRecord{ID: uuid.New(), Name: name}
	m.namespaces[name] = ns
	return ns, nil
}

func (m *memStore) ListNamespacesByIDs(_ context.Context, ids []uuid.UUID) ([]sso.NamespaceRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sso.NamespaceRecord
	for _, ns := range m.namespaces {
		if slices.Contains(ids, ns.ID) {
			out = append(out, ns)
		}
	}
	slices.SortFunc(out, func(a, b sso.NamespaceRecord) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (m *memStore) CreateSession(_ context.Context, userID uuid.UUID, nsID *uuid.UUID, hash []byte, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.sessions[string(hash)] = storedSession{
		id:         uuid.New(),
		userID:     userID,
		nsID:       nsID,
		createdAt:  now,
		lastUsedAt: now,
		expiresAt:  expiresAt,
	}
	return nil
}

func (m *memStore) LookupSession(_ context.Context, hash []byte, now time.Time, maxAge time.Duration) (sso.SessionRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[string(hash)]
	if !ok || s.revoked {
		return sso.SessionRecord{}, auth.ErrSessionNotFound
	}
	u, ok := m.usersByID[s.userID]
	if !ok || u.Disabled {
		return sso.SessionRecord{}, auth.ErrSessionNotFound
	}
	if !s.expiresAt.After(now) {
		return sso.SessionRecord{}, auth.ErrSessionNotFound
	}
	if maxAge > 0 && !s.createdAt.Add(maxAge).After(now) {
		return sso.SessionRecord{}, auth.ErrSessionNotFound
	}
	var nsName string
	if s.nsID != nil {
		for _, ns := range m.namespaces {
			if ns.ID == *s.nsID {
				nsName = ns.Name
				break
			}
		}
	}
	return sso.SessionRecord{
		ID:            s.id,
		UserID:        s.userID,
		Email:         u.Email,
		DisplayName:   u.DisplayName,
		NamespaceID:   s.nsID,
		NamespaceName: nsName,
		CreatedAt:     s.createdAt,
		LastUsedAt:    s.lastUsedAt,
		ExpiresAt:     s.expiresAt,
	}, nil
}

func (m *memStore) TouchSession(_ context.Context, sessionID uuid.UUID, newExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, s := range m.sessions {
		if s.id == sessionID && !s.revoked {
			s.lastUsedAt = time.Now()
			if newExpiresAt.After(s.expiresAt) {
				s.expiresAt = newExpiresAt
			}
			m.sessions[k] = s
			return nil
		}
	}
	return nil
}

func (m *memStore) UpdateSessionNamespace(_ context.Context, sessionID, userID uuid.UUID, namespaceID *uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, s := range m.sessions {
		if s.id == sessionID && s.userID == userID && !s.revoked {
			s.nsID = namespaceID
			m.sessions[k] = s
			return nil
		}
	}
	return nil
}

func (m *memStore) RevokeSessionByHash(_ context.Context, hash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[string(hash)]; ok {
		s.revoked = true
		m.sessions[string(hash)] = s
		m.revokedCount++
	}
	return nil
}

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	b, err := secretbox.ParseKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	return b
}

func newTestSSO(t *testing.T, secure bool) (*http.ServeMux, *fakeIDP, *memStore, *fga.Memory) {
	t.Helper()
	idp := newFakeIDP(t, "https://idp.example.test")
	prov, err := sso.NewOIDCProvider(sso.OIDCConfig{
		ID:             "google",
		DisplayName:    "Google",
		IssuerURL:      idp.issuer,
		ClientID:       "client-123",
		ClientSecret:   "secret-456",
		RedirectURL:    "https://ajs.example.test/auth/callback/google",
		AllowedDomains: []string{"example.test"},
		RequireHD:      true,
		HTTPClient:     &http.Client{Transport: handlerTransport{h: idp.handler()}},
	})
	if err != nil {
		t.Fatalf("NewOIDCProvider: %v", err)
	}
	store := newMemStore()
	authorizer := fga.NewMemory()
	h := sso.NewHandler(sso.HandlerConfig{
		Providers:        []*sso.OIDCProvider{prov},
		Store:            store,
		Authorizer:       authorizer,
		SecretKey:        testBox(t),
		DefaultNamespace: "default",
		AdminEmails:      []string{"admin@example.test"},
		SessionTTL:       8 * time.Hour,
		SecureCookies:    secure,
		TokenLogin:       true,
	})
	mux := http.NewServeMux()
	h.Register(mux)
	return mux, idp, store, authorizer
}

func startLogin(t *testing.T, mux *http.ServeMux, idp *fakeIDP, next string) (*http.Cookie, string, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/login/google?next="+url.QueryEscape(next), nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("login status = %d, want 302", res.StatusCode)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := res.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	q := loc.Query()
	if q.Get("hd") != "example.test" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected auth params: %v", q)
	}
	idp.mu.Lock()
	idp.lastChallenge = q.Get("code_challenge")
	idp.mu.Unlock()
	var stateCookie *http.Cookie
	for _, c := range res.Cookies() {
		if strings.HasSuffix(c.Name, "ajs_oidc_state") {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing state cookie")
	}
	return stateCookie, q.Get("state"), q.Get("nonce")
}

func TestSSOHappyPathAndProvisioning(t *testing.T) {
	mux, idp, store, authorizer := newTestSSO(t, true)

	// 1. /auth/providers advertises Google and token_login.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/providers", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"google"`) {
		t.Fatalf("providers = %d %s", rec.Code, rec.Body.String())
	}

	// 2. First login as allowed-domain user gets viewer in OpenFGA.
	stateCookie, state, nonce := startLogin(t, mux, idp, "/runs?status=failed")
	if stateCookie.Name != "__Host-ajs_oidc_state" || !stateCookie.Secure || !stateCookie.HttpOnly {
		t.Fatalf("unexpected state cookie: %+v", stateCookie)
	}
	now := time.Now()
	idp.nextClaims = map[string]any{
		"iss": idp.issuer, "aud": "client-123", "sub": "sub-alice",
		"email": "alice@example.test", "email_verified": true, "name": "Alice",
		"hd": "example.test", "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	cbReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=ok&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	mux.ServeHTTP(cbRec, cbReq)
	cbRes := cbRec.Result()
	defer func() { _ = cbRes.Body.Close() }()
	if cbRes.StatusCode != http.StatusSeeOther || cbRes.Header.Get("Location") != "/runs?status=failed" {
		t.Fatalf("callback = %d %q", cbRes.StatusCode, cbRes.Header.Get("Location"))
	}
	var sessCookie *http.Cookie
	for _, c := range cbRes.Cookies() {
		if c.Name == "__Host-ajs_session" {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.Secure || !sessCookie.HttpOnly {
		t.Fatalf("expected __Host-ajs_session secure HttpOnly cookie, got %+v", sessCookie)
	}

	// Verify OpenFGA has (user:<alice>, viewer, namespace:<default>) and NOT admin.
	aliceID := store.identities["google|sub-alice"]
	defNS := store.namespaces["default"].ID
	canRead, _ := authorizer.Check(context.Background(), auth.CheckRequest{
		Subject: auth.UserSubject(aliceID), Relation: "can_read", Object: auth.NamespaceObject(defNS),
	})
	canAdmin, _ := authorizer.Check(context.Background(), auth.CheckRequest{
		Subject: auth.UserSubject(aliceID), Relation: "can_admin", Object: auth.NamespaceObject(defNS),
	})
	if !canRead || canAdmin {
		t.Fatalf("alice perms: can_read=%v can_admin=%v, want true/false", canRead, canAdmin)
	}

	// 3. Admin revokes viewer -> Alice signing in again must NOT re-grant viewer,
	// and her previous session cookie is revoked (anti-fixation).
	_ = authorizer.WriteTuples(context.Background(), nil, []auth.Tuple{{
		User: auth.UserSubject(aliceID), Relation: "viewer", Object: auth.NamespaceObject(defNS),
	}})
	sc2, st2, nonce2 := startLogin(t, mux, idp, "/")
	idp.nextClaims["nonce"] = nonce2
	cbReq2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=ok2&state="+url.QueryEscape(st2), nil)
	cbReq2.AddCookie(sc2)
	cbReq2.AddCookie(sessCookie) // pre-existing session should be revoked
	cbRec2 := httptest.NewRecorder()
	mux.ServeHTTP(cbRec2, cbReq2)
	if cbRec2.Code != http.StatusSeeOther || cbRec2.Header().Get("Location") != "/" {
		t.Fatalf("second callback = %d %q", cbRec2.Code, cbRec2.Header().Get("Location"))
	}
	canReadAfter, _ := authorizer.Check(context.Background(), auth.CheckRequest{
		Subject: auth.UserSubject(aliceID), Relation: "can_read", Object: auth.NamespaceObject(defNS),
	})
	if canReadAfter {
		t.Fatal("revoked viewer role was re-granted on subsequent login")
	}
	if store.revokedCount != 1 {
		t.Fatalf("expected old session revoked to prevent fixation, got %d", store.revokedCount)
	}

	// 4. Bootstrap admin email receives admin role on first login.
	sc3, st3, nonce3 := startLogin(t, mux, idp, "/")
	idp.nextClaims = map[string]any{
		"iss": idp.issuer, "aud": "client-123", "sub": "sub-admin",
		"email": "admin@example.test", "email_verified": true, "name": "Admin",
		"hd": "example.test", "nonce": nonce3,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	cbReq3 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=ok3&state="+url.QueryEscape(st3), nil)
	cbReq3.AddCookie(sc3)
	cbRec3 := httptest.NewRecorder()
	mux.ServeHTTP(cbRec3, cbReq3)
	adminID := store.identities["google|sub-admin"]
	isAdmin, _ := authorizer.Check(context.Background(), auth.CheckRequest{
		Subject: auth.UserSubject(adminID), Relation: "can_admin", Object: auth.NamespaceObject(defNS),
	})
	if !isAdmin {
		t.Fatal("bootstrap admin email did not receive admin tuple in OpenFGA")
	}
}

func TestSSOSecurityRejections(t *testing.T) {
	now := time.Now()
	baseClaims := func(nonce string) map[string]any {
		return map[string]any{
			"iss": "https://idp.example.test", "aud": "client-123", "sub": "sub-1",
			"email": "user@example.test", "email_verified": true, "name": "User",
			"hd": "example.test", "nonce": nonce,
			"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		}
	}

	tests := []struct {
		name      string
		mutate    func(c map[string]any, idp *fakeIDP, state *string)
		wantError string
	}{
		{
			name:      "wrong hosted domain",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["hd"] = "outsider.test" },
			wantError: "domain_not_allowed",
		},
		{
			name:      "mismatched email domain with allowed hd",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["email"] = "user@outsider.test" },
			wantError: "domain_not_allowed",
		},
		{
			name:      "missing hosted domain (consumer gmail)",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { delete(c, "hd") },
			wantError: "domain_not_allowed",
		},
		{
			name:      "unverified email",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["email_verified"] = false },
			wantError: "email_not_verified",
		},
		{
			name:      "wrong nonce",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["nonce"] = "wrong" },
			wantError: "auth_failed",
		},
		{
			name:      "expired token",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["exp"] = now.Add(-time.Hour).Unix() },
			wantError: "auth_failed",
		},
		{
			name:      "wrong audience",
			mutate:    func(c map[string]any, _ *fakeIDP, _ *string) { c["aud"] = "other-client" },
			wantError: "auth_failed",
		},
		{
			name:      "alg none attack",
			mutate:    func(_ map[string]any, idp *fakeIDP, _ *string) { idp.nextAlg = "none" },
			wantError: "auth_failed",
		},
		{
			name:      "state mismatch",
			mutate:    func(_ map[string]any, _ *fakeIDP, st *string) { *st = "tampered" },
			wantError: "invalid_state",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mux, idp, _, _ := newTestSSO(t, false)
			sc, st, nonce := startLogin(t, mux, idp, "/")
			claims := baseClaims(nonce)
			tc.mutate(claims, idp, &st)
			idp.nextClaims = claims

			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=c&state="+url.QueryEscape(st), nil)
			req.AddCookie(sc)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			wantLoc := "/?auth_error=" + tc.wantError
			if got := rec.Header().Get("Location"); got != wantLoc {
				t.Fatalf("Location = %q, want %q", got, wantLoc)
			}
		})
	}
}

func TestSSOProvisioningRecoversAfterTransientFGAFailure(t *testing.T) {
	mux, idp, store, authorizer := newTestSSO(t, false)
	now := time.Now()

	// First login fails during OpenFGA write.
	authorizer.SetError(errors.New("fga down"))
	sc1, st1, nonce1 := startLogin(t, mux, idp, "/")
	idp.nextClaims = map[string]any{
		"iss": idp.issuer, "aud": "client-123", "sub": "sub-retry",
		"email": "retry@example.test", "email_verified": true, "name": "Retry",
		"hd": "example.test", "nonce": nonce1,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	req1 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=c1&state="+url.QueryEscape(st1), nil)
	req1.AddCookie(sc1)
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Header().Get("Location") != "/?auth_error=auth_failed" {
		t.Fatalf("expected auth_failed during fga outage, got %q", rec1.Header().Get("Location"))
	}

	// OpenFGA recovers -> retry provisions viewer cleanly because provisioned_at stayed NULL.
	authorizer.SetError(nil)
	sc2, st2, nonce2 := startLogin(t, mux, idp, "/")
	idp.nextClaims["nonce"] = nonce2
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=c2&state="+url.QueryEscape(st2), nil)
	req2.AddCookie(sc2)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusSeeOther || rec2.Header().Get("Location") != "/" {
		t.Fatalf("retry callback = %d %q", rec2.Code, rec2.Header().Get("Location"))
	}
	uid := store.identities["google|sub-retry"]
	defNS := store.namespaces["default"].ID
	canRead, _ := authorizer.Check(context.Background(), auth.CheckRequest{
		Subject: auth.UserSubject(uid), Relation: "can_read", Object: auth.NamespaceObject(defNS),
	})
	if !canRead {
		t.Fatal("user was not provisioned on retry after transient FGA failure")
	}
}

func TestSSOLogoutAndSanitizeNext(t *testing.T) {
	mux, _, store, _ := newTestSSO(t, false)
	secret, hash, _ := auth.NewSessionToken()
	_ = store.CreateSession(context.Background(), uuid.New(), nil, hash, time.Now().Add(time.Hour))

	// Missing CSRF header is rejected.
	reqNoCSRF := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/auth/logout", nil)
	reqNoCSRF.AddCookie(&http.Cookie{Name: "ajs_session", Value: secret})
	recNoCSRF := httptest.NewRecorder()
	mux.ServeHTTP(recNoCSRF, reqNoCSRF)
	if recNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("logout without CSRF = %d, want 403", recNoCSRF.Code)
	}

	// Cross-site Sec-Fetch-Site is rejected even with CSRF header.
	reqCrossSite := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/auth/logout", nil)
	reqCrossSite.Header.Set("X-AJS-CSRF", "1")
	reqCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	reqCrossSite.AddCookie(&http.Cookie{Name: "ajs_session", Value: secret})
	recCrossSite := httptest.NewRecorder()
	mux.ServeHTTP(recCrossSite, reqCrossSite)
	if recCrossSite.Code != http.StatusForbidden {
		t.Fatalf("logout cross-site = %d, want 403", recCrossSite.Code)
	}

	// Valid CSRF header revokes session and clears cookie.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/auth/logout", nil)
	req.Header.Set("X-AJS-CSRF", "1")
	req.AddCookie(&http.Cookie{Name: "ajs_session", Value: secret})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", rec.Code)
	}
	if store.revokedCount != 1 {
		t.Fatalf("revokedCount = %d, want 1", store.revokedCount)
	}

	cases := []struct{ in, want string }{
		{"", "/"},
		{"/runs", "/runs"},
		{"/jobs/foo?tab=runs", "/jobs/foo?tab=runs"},
		{"https://evil.test", "/"},
		{"//evil.test/steal", "/"},
		{"/bad\r\nheader", "/"},
	}
	for _, tc := range cases {
		if got := sso.SanitizeNext(tc.in); got != tc.want {
			t.Errorf("SanitizeNext(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOIDCProviderRequiresAllowedDomainsWhenRequireHD(t *testing.T) {
	_, err := sso.NewOIDCProvider(sso.OIDCConfig{
		ID:           "google",
		DisplayName:  "Google",
		IssuerURL:    "https://idp.example.test",
		ClientID:     "cid",
		ClientSecret: "csec",
		RedirectURL:  "https://ajs.example.test/auth/callback/google",
		RequireHD:    true,
	})
	if err == nil {
		t.Fatal("expected error when RequireHD is true without AllowedDomains")
	}
}

func TestSSOAuthMe(t *testing.T) {
	mux, idp, _, authorizer := newTestSSO(t, true)

	// Unauthenticated call returns 401 with no-store headers.
	unauthRec := httptest.NewRecorder()
	mux.ServeHTTP(unauthRec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/me", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /auth/me = %d, want 401", unauthRec.Code)
	}
	if got := unauthRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}

	// Sign in as bootstrap admin so all scopes are granted.
	sc, st, nonce := startLogin(t, mux, idp, "/auth/me")
	now := time.Now()
	idp.nextClaims = map[string]any{
		"iss": idp.issuer, "aud": "client-123", "sub": "sub-me-admin",
		"email": "admin@example.test", "email_verified": true, "name": "Admin User",
		"hd": "example.test", "nonce": nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	cbReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/callback/google?code=me&state="+url.QueryEscape(st), nil)
	cbReq.AddCookie(sc)
	cbRec := httptest.NewRecorder()
	mux.ServeHTTP(cbRec, cbReq)
	var sessCookie *http.Cookie
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == "__Host-ajs_session" {
			sessCookie = c
		}
	}
	if sessCookie == nil {
		t.Fatal("missing session cookie after callback")
	}

	// Authenticated /auth/me returns identity, namespace, and scopes.
	meReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/me", nil)
	meReq.AddCookie(sessCookie)
	meRec := httptest.NewRecorder()
	mux.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("/auth/me = %d %s", meRec.Code, meRec.Body.String())
	}
	var payload struct {
		Authenticated       bool     `json:"authenticated"`
		Provider            string   `json:"provider"`
		UserID              string   `json:"user_id"`
		Email               string   `json:"email"`
		Name                string   `json:"name"`
		DisplayName         string   `json:"display_name"`
		HostedDomain        string   `json:"hosted_domain"`
		ExpiresAt           string   `json:"expires_at"`
		Namespace           string   `json:"namespace"`
		AvailableNamespaces []string `json:"available_namespaces"`
		Scopes              []string `json:"scopes"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /auth/me: %v", err)
	}
	if !payload.Authenticated || payload.Provider != "google" || payload.Email != "admin@example.test" ||
		payload.DisplayName != "Admin User" || payload.HostedDomain != "example.test" ||
		payload.Namespace != "default" || !slices.Contains(payload.Scopes, "admin") ||
		!slices.Contains(payload.AvailableNamespaces, "default") || payload.ExpiresAt == "" {
		t.Fatalf("unexpected /auth/me payload: %+v", payload)
	}

	// OpenFGA outage fails closed with 503.
	authorizer.SetError(errors.New("fga unreachable"))
	meFailReq := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/auth/me", nil)
	meFailReq.AddCookie(sessCookie)
	meFailRec := httptest.NewRecorder()
	mux.ServeHTTP(meFailRec, meFailReq)
	if meFailRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("/auth/me during FGA outage = %d, want 503", meFailRec.Code)
	}
}
