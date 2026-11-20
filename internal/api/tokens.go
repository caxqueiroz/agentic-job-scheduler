package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// TokenServer implements ajs.v1.TokenService. Tokens are always created,
// listed and revoked in the caller's namespace.
type TokenServer struct{ *handlers }

var _ ajsv1connect.TokenServiceHandler = (*TokenServer)(nil)

// CreateToken mints a token in the caller's namespace.
func (s *TokenServer) CreateToken(ctx context.Context, req *connect.Request[ajsv1.CreateTokenRequest]) (*connect.Response[ajsv1.CreateTokenResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	scopes := make([]auth.Scope, 0, len(req.Msg.GetScopes()))
	for _, sc := range req.Msg.GetScopes() {
		v, ok := scopeFromProto[sc]
		if !ok {
			return nil, invalidArgument("unknown scope %v", sc)
		}
		scopes = append(scopes, v)
	}
	if _, err := tokens.ValidateRequest(req.Msg.GetName(), scopes); err != nil {
		return nil, invalidArgument("%v", err)
	}
	tok, secret, err := tokens.Mint(ctx, s.q, p.NamespaceID, req.Msg.GetName(), scopes)
	if err != nil {
		return nil, s.internalError(ctx, "create token failed", err)
	}
	s.logger.InfoContext(ctx, "token created", "namespace_id", p.NamespaceID.String(),
		"token_id", tok.ID.String(), "scopes", tok.Scopes, "created_by", p.TokenID.String())
	return connect.NewResponse(&ajsv1.CreateTokenResponse{
		Token: tokenToProto(tok), Secret: secret, Namespace: p.NamespaceName,
	}), nil
}

// ListTokens lists tokens, newest first.
func (s *TokenServer) ListTokens(ctx context.Context, req *connect.Request[ajsv1.ListTokensRequest]) (*connect.Response[ajsv1.ListTokensResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, has, err := decodeCursor(req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListTokens(ctx, db.ListTokensParams{
		NamespaceID: p.NamespaceID, HasCursor: has, CursorCreatedAt: c.CreatedAt, CursorID: c.ID, RowLimit: size + 1,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list tokens failed", err)
	}
	resp := &ajsv1.ListTokensResponse{Tokens: []*ajsv1.Token{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		resp.NextPageToken = encodeCursor(cursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	for _, t := range rows {
		resp.Tokens = append(resp.Tokens, tokenToProto(t))
	}
	return connect.NewResponse(resp), nil
}

// RevokeToken revokes a token of the caller's namespace.
func (s *TokenServer) RevokeToken(ctx context.Context, req *connect.Request[ajsv1.RevokeTokenRequest]) (*connect.Response[ajsv1.RevokeTokenResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.Msg.GetId())
	if err != nil {
		return nil, invalidArgument("id must be a UUID")
	}
	tok, err := s.q.RevokeToken(ctx, db.RevokeTokenParams{NamespaceID: p.NamespaceID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("token")
	}
	if err != nil {
		return nil, s.internalError(ctx, "revoke token failed", err)
	}
	s.logger.InfoContext(ctx, "token revoked", "namespace_id", p.NamespaceID.String(),
		"token_id", tok.ID.String(), "revoked_by", p.TokenID.String())
	return connect.NewResponse(&ajsv1.RevokeTokenResponse{Token: tokenToProto(tok)}), nil
}

// WhoAmI describes the caller's token. Any valid token may call it.
func (s *TokenServer) WhoAmI(ctx context.Context, _ *connect.Request[ajsv1.WhoAmIRequest]) (*connect.Response[ajsv1.WhoAmIResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	tok, err := s.q.GetToken(ctx, db.GetTokenParams{NamespaceID: p.NamespaceID, ID: p.TokenID})
	if err != nil {
		return nil, s.internalError(ctx, "get token failed", err)
	}
	return connect.NewResponse(&ajsv1.WhoAmIResponse{Token: tokenToProto(tok), Namespace: p.NamespaceName}), nil
}
