package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
)

func TestNewTokenRoundTrip(t *testing.T) {
	secret, hash, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if !strings.HasPrefix(secret, TokenPrefix) {
		t.Fatalf("secret %q lacks prefix", secret[:4])
	}
	if got := HashToken(secret); string(got) != string(hash) {
		t.Fatal("HashToken(secret) differs from the returned hash")
	}
	if len(hash) != 32 {
		t.Fatalf("hash length = %d, want 32", len(hash))
	}
	parsed, err := ParseBearer("Bearer " + secret)
	if err != nil || parsed != secret {
		t.Fatalf("ParseBearer = %v, want the secret back", err)
	}
	other, _, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	if other == secret {
		t.Fatal("two tokens are equal")
	}
}

func TestParseBearer(t *testing.T) {
	good, _, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken: %v", err)
	}
	tests := []struct {
		name   string
		header string
		ok     bool
	}{
		{"bearer", "Bearer " + good, true},
		{"lowercase scheme", "bearer " + good, true},
		{"empty", "", false},
		{"basic scheme", "Basic " + good, false},
		{"no prefix", "Bearer " + strings.TrimPrefix(good, TokenPrefix), false},
		{"short", "Bearer ajs_abc", false},
		{"bad base64", "Bearer ajs_" + strings.Repeat("*", 43), false},
		{"no scheme", good, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseBearer(tt.header)
			if (err == nil) != tt.ok {
				t.Fatalf("ParseBearer err = %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestPrincipalHas(t *testing.T) {
	tests := []struct {
		scopes []Scope
		want   Scope
		ok     bool
	}{
		{[]Scope{ScopeRead}, ScopeRead, true},
		{[]Scope{ScopeRead}, ScopeRun, false},
		{[]Scope{ScopeRun}, ScopeRead, false},
		{[]Scope{ScopeApprove}, ScopeRun, false},
		{[]Scope{ScopeAdmin}, ScopeRun, true},
		{[]Scope{ScopeAdmin}, ScopeApprove, true},
	}
	for _, tt := range tests {
		if got := (Principal{Scopes: tt.scopes}).Has(tt.want); got != tt.ok {
			t.Errorf("%v.Has(%s) = %v, want %v", tt.scopes, tt.want, got, tt.ok)
		}
	}
}

func TestParseScope(t *testing.T) {
	for _, s := range AllScopes {
		if _, err := ParseScope(string(s)); err != nil {
			t.Errorf("ParseScope(%s): %v", s, err)
		}
	}
	if _, err := ParseScope("root"); err == nil {
		t.Error("ParseScope(root) succeeded")
	}
}

type fakeStore struct {
	tokens  map[string]Principal
	err     error
	touched int
}

func (f *fakeStore) LookupToken(_ context.Context, hash []byte) (Principal, error) {
	if f.err != nil {
		return Principal{}, f.err
	}
	p, ok := f.tokens[string(hash)]
	if !ok {
		return Principal{}, ErrTokenNotFound
	}
	return p, nil
}

func (f *fakeStore) TouchToken(context.Context, Principal) error {
	f.touched++
	return nil
}

func TestAuthorize(t *testing.T) {
	readTok, readHash, _ := NewToken()
	unknownTok, _, _ := NewToken()
	readP := Principal{TokenID: uuid.New(), NamespaceID: uuid.New(), Scopes: []Scope{ScopeRead}}
	store := &fakeStore{tokens: map[string]Principal{string(readHash): readP}}
	required := map[string]Scope{"/svc/Read": ScopeRead, "/svc/Run": ScopeRun}
	i := NewInterceptor(store, required, slog.New(slog.DiscardHandler))

	tests := []struct {
		name      string
		procedure string
		header    string
		want      connect.Code
	}{
		{"ok", "/svc/Read", "Bearer " + readTok, 0},
		{"no token", "/svc/Read", "", connect.CodeUnauthenticated},
		{"malformed", "/svc/Read", "Bearer nope", connect.CodeUnauthenticated},
		{"unknown token", "/svc/Read", "Bearer " + unknownTok, connect.CodeUnauthenticated},
		{"missing scope", "/svc/Run", "Bearer " + readTok, connect.CodePermissionDenied},
		{"procedure not in table", "/svc/Other", "Bearer " + readTok, connect.CodePermissionDenied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, err := i.Authorize(context.Background(), tt.procedure, tt.header)
			if tt.want == 0 {
				if err != nil {
					t.Fatalf("Authorize: %v", err)
				}
				p, ok := FromContext(ctx)
				if !ok || p.NamespaceID != readP.NamespaceID {
					t.Fatal("principal not in context")
				}
				return
			}
			if got := connect.CodeOf(err); got != tt.want {
				t.Fatalf("code = %v, want %v (err %v)", got, tt.want, err)
			}
			if _, ok := FromContext(ctx); ok {
				t.Fatal("principal set on failure")
			}
		})
	}

	store.err = errors.New("db down")
	if _, err := i.Authorize(context.Background(), "/svc/Read", "Bearer "+readTok); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("store failure code = %v, want unavailable", connect.CodeOf(err))
	}
}

type fakeSessionStore struct {
	sessions map[string]Principal
	err      error
	touched  int
}

func (f *fakeSessionStore) LookupSession(_ context.Context, hash []byte) (Principal, error) {
	if f.err != nil {
		return Principal{}, f.err
	}
	p, ok := f.sessions[string(hash)]
	if !ok {
		return Principal{}, ErrSessionNotFound
	}
	return p, nil
}

func (f *fakeSessionStore) TouchSession(context.Context, Principal) error {
	f.touched++
	return nil
}

type fakeAuthorizer struct {
	allowed map[CheckRequest]bool
	err     error
}

func (f *fakeAuthorizer) Check(_ context.Context, req CheckRequest) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.allowed[req], nil
}

func (f *fakeAuthorizer) BatchCheck(_ context.Context, reqs []CheckRequest) ([]bool, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := make([]bool, len(reqs))
	for i, r := range reqs {
		out[i] = f.allowed[r]
	}
	return out, nil
}

func (f *fakeAuthorizer) ListObjects(context.Context, string, string, string) ([]string, error) {
	return nil, f.err
}

func (f *fakeAuthorizer) ReadTuples(context.Context, string) ([]Tuple, error) {
	return nil, f.err
}

func (f *fakeAuthorizer) WriteTuples(context.Context, []Tuple, []Tuple) error {
	return f.err
}

func (f *fakeAuthorizer) Ping(context.Context) error { return f.err }

func TestSessionTokenRoundTrip(t *testing.T) {
	secret, hash, err := NewSessionToken()
	if err != nil {
		t.Fatalf("NewSessionToken: %v", err)
	}
	if !strings.HasPrefix(secret, SessionPrefix) {
		t.Fatalf("secret lacks prefix")
	}
	if len(hash) != 32 {
		t.Fatalf("hash len = %d, want 32", len(hash))
	}
	parsed, err := ParseSessionToken(secret)
	if err != nil || parsed != secret {
		t.Fatalf("ParseSessionToken = (%q, %v)", parsed, err)
	}
	if _, err := ParseSessionToken("ajs_not_a_session"); err == nil {
		t.Fatal("expected error for wrong prefix")
	}
	if got := SessionCookieName(true); got != "__Host-ajs_session" {
		t.Fatalf("secure cookie name = %q", got)
	}
	if got := SessionCookieName(false); got != "ajs_session" {
		t.Fatalf("plain cookie name = %q", got)
	}
}

func TestAuthorizeSessionAndOpenFGA(t *testing.T) {
	sessSecret, sessHash, _ := NewSessionToken()
	noNsSecret, noNsHash, _ := NewSessionToken()
	uid := uuid.New()
	nsID := uuid.New()
	sessP := Principal{
		Kind: KindSession, UserID: uid, SessionID: uuid.New(), DisplayName: "Alice",
		NamespaceID: nsID, NamespaceName: "default",
	}
	noNsP := Principal{Kind: KindSession, UserID: uid, SessionID: uuid.New(), DisplayName: "Alice"}
	sessions := &fakeSessionStore{sessions: map[string]Principal{
		string(sessHash): sessP,
		string(noNsHash): noNsP,
	}}
	fga := &fakeAuthorizer{allowed: map[CheckRequest]bool{
		{Subject: UserSubject(uid), Relation: "can_read", Object: NamespaceObject(nsID)}: true,
	}}
	required := map[string]Scope{
		"/svc/WhoAmI": ScopeRead,
		"/svc/Read":   ScopeRead,
		"/svc/Run":    ScopeRun,
	}
	i := NewInterceptor(&fakeStore{}, required, slog.New(slog.DiscardHandler)).WithSSO(sessions, fga, true, "/svc/WhoAmI")

	withCookie := func(val string, withCSRF bool) http.Header {
		h := http.Header{"Cookie": {"__Host-ajs_session=" + val}}
		if withCSRF {
			h.Set("Connect-Protocol-Version", "1")
		}
		return h
	}

	withCrossSite := func(val string) http.Header {
		h := withCookie(val, true)
		h.Set("Sec-Fetch-Site", "cross-site")
		return h
	}

	tests := []struct {
		name   string
		proc   string
		method string
		hdr    http.Header
		want   connect.Code
	}{
		{"allowed via openfga", "/svc/Read", http.MethodPost, withCookie(sessSecret, true), 0},
		{"denied via openfga", "/svc/Run", http.MethodPost, withCookie(sessSecret, true), connect.CodePermissionDenied},
		{"missing csrf header", "/svc/Read", http.MethodPost, withCookie(sessSecret, false), connect.CodePermissionDenied},
		{"cross-site sec-fetch-site rejected", "/svc/Read", http.MethodPost, withCrossSite(sessSecret), connect.CodePermissionDenied},
		{"non-post rejected", "/svc/Read", http.MethodGet, withCookie(sessSecret, true), connect.CodePermissionDenied},
		{"auth_only allowed with no namespace", "/svc/WhoAmI", http.MethodPost, withCookie(noNsSecret, true), 0},
		{"read denied with no namespace", "/svc/Read", http.MethodPost, withCookie(noNsSecret, true), connect.CodePermissionDenied},
		{"unknown session cookie", "/svc/Read", http.MethodPost, withCookie("ajs_sess_bad", true), connect.CodeUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, err := i.AuthorizeHeaders(context.Background(), tt.proc, tt.method, tt.hdr)
			if tt.want == 0 {
				if err != nil {
					t.Fatalf("AuthorizeHeaders: %v", err)
				}
				p, ok := FromContext(ctx)
				if !ok || !p.IsSession() || p.UserID != uid {
					t.Fatalf("unexpected principal: %+v", p)
				}
				return
			}
			if got := connect.CodeOf(err); got != tt.want {
				t.Fatalf("code = %v, want %v (err=%v)", got, tt.want, err)
			}
		})
	}

	// OpenFGA outage must fail closed with CodeUnavailable.
	fga.err = errors.New("fga unreachable")
	if _, err := i.AuthorizeHeaders(context.Background(), "/svc/Read", http.MethodPost, withCookie(sessSecret, true)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("fga error code = %v, want unavailable", connect.CodeOf(err))
	}
}
