package auth

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// Scope is a permission carried by a token.
type Scope string

// Scopes a token can carry. Admin implies every other scope.
const (
	ScopeRead    Scope = "read"
	ScopeRun     Scope = "run"
	ScopeApprove Scope = "approve"
	ScopeAdmin   Scope = "admin"
)

// ScopeAuthenticated is not a token scope: a procedure that requires it
// accepts every valid token, whatever scopes it holds. Tokens cannot be
// minted with it; ParseScope refuses it.
const ScopeAuthenticated Scope = "authenticated"

// AllScopes lists every valid scope.
var AllScopes = []Scope{ScopeRead, ScopeRun, ScopeApprove, ScopeAdmin}

// ParseScope validates a scope name.
func ParseScope(s string) (Scope, error) {
	sc := Scope(s)
	if !slices.Contains(AllScopes, sc) {
		return "", fmt.Errorf("unknown scope %q", s)
	}
	return sc, nil
}

// Principal is the authenticated caller.
type Principal struct {
	TokenID       uuid.UUID
	NamespaceID   uuid.UUID
	NamespaceName string
	Scopes        []Scope
}

// Has reports whether the principal holds scope s. Admin holds every scope.
func (p Principal) Has(s Scope) bool {
	return slices.Contains(p.Scopes, ScopeAdmin) || slices.Contains(p.Scopes, s)
}

type principalKey struct{}

// WithPrincipal returns a context carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// Slot lets an outer interceptor (logging) see the principal that the auth
// interceptor finds further in.
type Slot struct {
	p  Principal
	ok bool
}

type slotKey struct{}

// WithSlot returns a context carrying an empty slot.
func WithSlot(ctx context.Context) (context.Context, *Slot) {
	s := &Slot{}
	return context.WithValue(ctx, slotKey{}, s), s
}

// Principal returns the principal recorded in the slot.
func (s *Slot) Principal() (Principal, bool) { return s.p, s.ok }

func fillSlot(ctx context.Context, p Principal) {
	if s, ok := ctx.Value(slotKey{}).(*Slot); ok {
		s.p, s.ok = p, true
	}
}

// FromContext returns the principal set by the interceptor.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
