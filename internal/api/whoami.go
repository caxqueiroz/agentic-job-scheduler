package api

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// AuthServer implements ajs.v1.AuthService.
type AuthServer struct{ *handlers }

var _ ajsv1connect.AuthServiceHandler = (*AuthServer)(nil)

// WhoAmI returns the caller's active namespace, effective scopes, identity, and
// accessible namespaces.
func (s *AuthServer) WhoAmI(ctx context.Context, _ *connect.Request[ajsv1.WhoAmIRequest]) (*connect.Response[ajsv1.WhoAmIResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsSession() {
		scopes := make([]ajsv1.Scope, 0, len(p.Scopes))
		for _, sc := range p.Scopes {
			scopes = append(scopes, scopeToProto[sc])
		}
		return connect.NewResponse(&ajsv1.WhoAmIResponse{
			Namespace:           p.NamespaceName,
			Scopes:              scopes,
			TokenId:             p.TokenID.String(),
			TokenName:           p.TokenName,
			AuthMethod:          ajsv1.AuthMethod_AUTH_METHOD_TOKEN,
			AvailableNamespaces: []string{p.NamespaceName},
		}), nil
	}

	if s.authorizer == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("authorization is unavailable"))
	}

	avail, err := s.accessibleNamespaces(ctx, p.UserID)
	if err != nil {
		return nil, s.internalError(ctx, "list accessible namespaces failed", err)
	}
	availNames := make([]string, 0, len(avail))
	for _, n := range avail {
		availNames = append(availNames, n.Name)
	}

	activeID := p.NamespaceID
	activeName := p.NamespaceName
	// If the session's active namespace is empty or no longer readable, pick
	// the first accessible namespace if one exists and persist the fallback.
	if activeID == uuid.Nil || !slices.Contains(availNames, activeName) {
		if len(avail) > 0 {
			activeID = avail[0].ID
			activeName = avail[0].Name
			nsCopy := activeID
			_, _ = s.q.UpdateUserSessionNamespace(ctx, db.UpdateUserSessionNamespaceParams{
				ID: p.SessionID, UserID: p.UserID, NamespaceID: &nsCopy,
			})
		} else {
			activeID = uuid.Nil
			activeName = ""
		}
	}

	var scopes []ajsv1.Scope
	if activeID != uuid.Nil {
		scopes, err = s.effectiveScopes(ctx, p.UserID, activeID)
		if err != nil {
			return nil, s.internalError(ctx, "check effective scopes failed", err)
		}
	}

	return connect.NewResponse(&ajsv1.WhoAmIResponse{
		Namespace:           activeName,
		Scopes:              scopes,
		AuthMethod:          ajsv1.AuthMethod_AUTH_METHOD_SSO,
		UserId:              p.UserID.String(),
		DisplayName:         p.DisplayName,
		AvailableNamespaces: availNames,
	}), nil
}

// SwitchNamespace switches an SSO session's active namespace after verifying
// can_read in OpenFGA.
func (s *AuthServer) SwitchNamespace(ctx context.Context, req *connect.Request[ajsv1.SwitchNamespaceRequest]) (*connect.Response[ajsv1.SwitchNamespaceResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !p.IsSession() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("only SSO sessions can switch namespaces"))
	}
	if s.authorizer == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("authorization is unavailable"))
	}
	name := req.Msg.GetNamespace()
	if name == "" {
		return nil, invalidArgument("namespace is required")
	}
	ns, err := s.q.GetNamespaceByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("namespace")
	}
	if err != nil {
		return nil, s.internalError(ctx, "look up namespace failed", err)
	}
	allowed, err := s.authorizer.Check(ctx, auth.CheckRequest{
		Subject:  auth.UserSubject(p.UserID),
		Relation: "can_read",
		Object:   auth.NamespaceObject(ns.ID),
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("authorization is unavailable"))
	}
	if !allowed {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("no access to namespace"))
	}
	nsID := ns.ID
	n, err := s.q.UpdateUserSessionNamespace(ctx, db.UpdateUserSessionNamespaceParams{
		ID: p.SessionID, UserID: p.UserID, NamespaceID: &nsID,
	})
	if err != nil {
		return nil, s.internalError(ctx, "update session namespace failed", err)
	}
	if n == 0 {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("session is no longer active"))
	}
	scopes, err := s.effectiveScopes(ctx, p.UserID, ns.ID)
	if err != nil {
		return nil, s.internalError(ctx, "check effective scopes failed", err)
	}
	return connect.NewResponse(&ajsv1.SwitchNamespaceResponse{
		Namespace: ns.Name,
		Scopes:    scopes,
	}), nil
}

func (s *AuthServer) accessibleNamespaces(ctx context.Context, userID uuid.UUID) ([]db.Namespace, error) {
	objs, err := s.authorizer.ListObjects(ctx, auth.UserSubject(userID), "can_read", "namespace")
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(objs))
	for _, obj := range objs {
		if id, ok := auth.ParseNamespaceObject(obj); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return s.q.ListNamespacesByIDs(ctx, ids)
}

func (s *AuthServer) effectiveScopes(ctx context.Context, userID, nsID uuid.UUID) ([]ajsv1.Scope, error) {
	sub := auth.UserSubject(userID)
	obj := auth.NamespaceObject(nsID)
	checks := make([]auth.CheckRequest, len(auth.AllScopes))
	for i, sc := range auth.AllScopes {
		rel, _ := auth.ScopeRelation(sc)
		checks[i] = auth.CheckRequest{Subject: sub, Relation: rel, Object: obj}
	}
	results, err := s.authorizer.BatchCheck(ctx, checks)
	if err != nil {
		return nil, err
	}
	out := make([]ajsv1.Scope, 0, len(auth.AllScopes))
	for i, ok := range results {
		if ok {
			out = append(out, scopeToProto[auth.AllScopes[i]])
		}
	}
	return out, nil
}
