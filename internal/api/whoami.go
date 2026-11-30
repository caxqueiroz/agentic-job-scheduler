package api

import (
	"context"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

// AuthServer implements ajs.v1.AuthService.
type AuthServer struct{}

var _ ajsv1connect.AuthServiceHandler = AuthServer{}

// WhoAmI returns the caller's namespace, scopes and token ID.
func (AuthServer) WhoAmI(ctx context.Context, _ *connect.Request[ajsv1.WhoAmIRequest]) (*connect.Response[ajsv1.WhoAmIResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	scopes := make([]ajsv1.Scope, 0, len(p.Scopes))
	for _, s := range p.Scopes {
		scopes = append(scopes, scopeToProto[s])
	}
	return connect.NewResponse(&ajsv1.WhoAmIResponse{
		Namespace: p.NamespaceName,
		Scopes:    scopes,
		TokenId:   p.TokenID.String(),
		TokenName: p.TokenName,
	}), nil
}
