package auth

import (
	"context"
	"errors"
	"log/slog"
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
