package api_test

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestWhoAmI(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	tests := []struct {
		name       string
		namespace  string
		scopes     []auth.Scope
		wantScopes []ajsv1.Scope
	}{
		{"read token", "team-a", []auth.Scope{auth.ScopeRead}, []ajsv1.Scope{ajsv1.Scope_SCOPE_READ}},
		{"read and run", "team-b", []auth.Scope{auth.ScopeRun, auth.ScopeRead}, []ajsv1.Scope{ajsv1.Scope_SCOPE_READ, ajsv1.Scope_SCOPE_RUN}},
		{"admin", "team-c", []auth.Scope{auth.ScopeAdmin}, []ajsv1.Scope{ajsv1.Scope_SCOPE_ADMIN}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := h.clients(h.token(tc.namespace, tc.scopes...))
			resp, err := c.auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
			if err != nil {
				t.Fatalf("WhoAmI: %v", err)
			}
			if got := resp.Msg.GetNamespace(); got != tc.namespace {
				t.Errorf("namespace = %q, want %q", got, tc.namespace)
			}
			got := slices.Clone(resp.Msg.GetScopes())
			slices.Sort(got)
			if !slices.Equal(got, tc.wantScopes) {
				t.Errorf("scopes = %v, want %v", got, tc.wantScopes)
			}
			if _, err := uuid.Parse(resp.Msg.GetTokenId()); err != nil {
				t.Errorf("token_id %q is not a UUID: %v", resp.Msg.GetTokenId(), err)
			}
		})
	}

	_, err := h.clients("").auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
	wantCode(t, err, connect.CodeUnauthenticated)
}
