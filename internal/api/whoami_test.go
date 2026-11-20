package api_test

import (
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestWhoAmI(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		scopes []auth.Scope
		want   []ajsv1.Scope
	}{
		{"read", []auth.Scope{auth.ScopeRead}, []ajsv1.Scope{ajsv1.Scope_SCOPE_READ}},
		{"approve only", []auth.Scope{auth.ScopeApprove}, []ajsv1.Scope{ajsv1.Scope_SCOPE_APPROVE}},
		{"run only", []auth.Scope{auth.ScopeRun}, []ajsv1.Scope{ajsv1.Scope_SCOPE_RUN}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := h.clients(h.token("team-a", tc.scopes...))
			resp, err := c.tokens.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
			if err != nil {
				t.Fatalf("WhoAmI: %v", err)
			}
			if resp.Msg.GetNamespace() != "team-a" || !slices.Equal(resp.Msg.GetToken().GetScopes(), tc.want) {
				t.Fatalf("WhoAmI = %v", resp.Msg)
			}
		})
	}
	for _, token := range []string{"", "ajs_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		_, err := h.clients(token).tokens.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
		wantCode(t, err, connect.CodeUnauthenticated)
	}
}

// ScopeAuthenticated is never a token scope.
func TestScopeAuthenticatedIsNotMintable(t *testing.T) {
	if _, err := auth.ParseScope(string(auth.ScopeAuthenticated)); err == nil {
		t.Fatal("ParseScope accepted the authenticated pseudo-scope")
	}
}
