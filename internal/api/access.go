package api

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// AccessServer implements ajs.v1.AccessService on top of OpenFGA and Postgres
// user records. Every method requires scope admin.
type AccessServer struct{ *handlers }

var _ ajsv1connect.AccessServiceHandler = (*AccessServer)(nil)

var groupSlugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

var roleToProto = map[auth.NamespaceRole]ajsv1.NamespaceRole{
	auth.RoleViewer:   ajsv1.NamespaceRole_NAMESPACE_ROLE_VIEWER,
	auth.RoleRunner:   ajsv1.NamespaceRole_NAMESPACE_ROLE_RUNNER,
	auth.RoleApprover: ajsv1.NamespaceRole_NAMESPACE_ROLE_APPROVER,
	auth.RoleAdmin:    ajsv1.NamespaceRole_NAMESPACE_ROLE_ADMIN,
}

var roleFromProto = map[ajsv1.NamespaceRole]auth.NamespaceRole{
	ajsv1.NamespaceRole_NAMESPACE_ROLE_VIEWER:   auth.RoleViewer,
	ajsv1.NamespaceRole_NAMESPACE_ROLE_RUNNER:   auth.RoleRunner,
	ajsv1.NamespaceRole_NAMESPACE_ROLE_APPROVER: auth.RoleApprover,
	ajsv1.NamespaceRole_NAMESPACE_ROLE_ADMIN:    auth.RoleAdmin,
}

// ListNamespaceAccess returns the OpenFGA role grants on the caller's active namespace.
func (s *AccessServer) ListNamespaceAccess(ctx context.Context, _ *connect.Request[ajsv1.ListNamespaceAccessRequest]) (*connect.Response[ajsv1.ListNamespaceAccessResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.authorizer == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("OpenFGA is not configured"))
	}
	tuples, err := s.authorizer.ReadTuples(ctx, auth.NamespaceObject(p.NamespaceID))
	if err != nil {
		return nil, s.internalError(ctx, "read namespace access failed", err)
	}

	var userIDs []uuid.UUID
	for _, t := range tuples {
		if uid, ok := auth.ParseUserSubject(t.User); ok {
			userIDs = append(userIDs, uid)
		}
	}
	usersByID := map[uuid.UUID]db.User{}
	if len(userIDs) > 0 {
		rows, err := s.q.GetUsersByIDs(ctx, userIDs)
		if err != nil {
			return nil, s.internalError(ctx, "load users failed", err)
		}
		for _, u := range rows {
			usersByID[u.ID] = u
		}
	}

	grants := make([]*ajsv1.AccessGrant, 0, len(tuples))
	for _, t := range tuples {
		role, err := auth.ParseNamespaceRole(t.Relation)
		if err != nil {
			continue
		}
		if uid, ok := auth.ParseUserSubject(t.User); ok {
			g := &ajsv1.AccessGrant{
				SubjectKind: ajsv1.SubjectKind_SUBJECT_KIND_USER,
				SubjectId:   uid.String(),
				Role:        roleToProto[role],
			}
			if u, found := usersByID[uid]; found {
				g.DisplayName = u.DisplayName
				g.Email = u.Email
				g.Disabled = u.DisabledAt.Valid
			}
			grants = append(grants, g)
			continue
		}
		if groupObj, ok := strings.CutSuffix(t.User, "#member"); ok {
			if groupID, ok := strings.CutPrefix(groupObj, "group:"); ok {
				grants = append(grants, &ajsv1.AccessGrant{
					SubjectKind: ajsv1.SubjectKind_SUBJECT_KIND_GROUP,
					SubjectId:   groupID,
					DisplayName: groupID,
					Role:        roleToProto[role],
				})
			}
		}
	}
	slices.SortFunc(grants, func(a, b *ajsv1.AccessGrant) int {
		if a.GetSubjectKind() != b.GetSubjectKind() {
			return int(a.GetSubjectKind()) - int(b.GetSubjectKind())
		}
		if a.GetEmail() != b.GetEmail() {
			return strings.Compare(strings.ToLower(a.GetEmail()), strings.ToLower(b.GetEmail()))
		}
		if a.GetSubjectId() != b.GetSubjectId() {
			return strings.Compare(a.GetSubjectId(), b.GetSubjectId())
		}
		return int(a.GetRole()) - int(b.GetRole())
	})
	return connect.NewResponse(&ajsv1.ListNamespaceAccessResponse{
		Namespace: p.NamespaceName,
		Grants:    grants,
	}), nil
}

// ListKnownUsers searches active SSO users for role assignment.
func (s *AccessServer) ListKnownUsers(ctx context.Context, req *connect.Request[ajsv1.ListKnownUsersRequest]) (*connect.Response[ajsv1.ListKnownUsersResponse], error) {
	if _, err := principal(ctx); err != nil {
		return nil, err
	}
	limit := req.Msg.GetLimit()
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.q.ListUsersByQuery(ctx, db.ListUsersByQueryParams{
		Query:    strings.TrimSpace(req.Msg.GetQuery()),
		RowLimit: limit,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list users failed", err)
	}
	out := make([]*ajsv1.KnownUser, 0, len(rows))
	for _, u := range rows {
		out = append(out, knownUserToProto(u))
	}
	return connect.NewResponse(&ajsv1.ListKnownUsersResponse{Users: out}), nil
}

// GrantNamespaceRole writes an OpenFGA role tuple in the caller's active namespace.
func (s *AccessServer) GrantNamespaceRole(ctx context.Context, req *connect.Request[ajsv1.GrantNamespaceRoleRequest]) (*connect.Response[ajsv1.GrantNamespaceRoleResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.authorizer == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("OpenFGA is not configured"))
	}
	role, ok := roleFromProto[req.Msg.GetRole()]
	if !ok {
		return nil, invalidArgument("invalid namespace role")
	}
	sub, grant, err := s.resolveSubject(ctx, req.Msg.GetSubjectKind(), req.Msg.GetSubjectId(), role)
	if err != nil {
		return nil, err
	}
	tuple := auth.Tuple{User: sub, Relation: string(role), Object: auth.NamespaceObject(p.NamespaceID)}
	if err := s.authorizer.WriteTuples(ctx, []auth.Tuple{tuple}, nil); err != nil {
		return nil, s.internalError(ctx, "grant namespace role failed", err)
	}
	s.logger.InfoContext(ctx, "namespace role granted",
		"namespace_id", p.NamespaceID.String(), "role", string(role),
		"subject_kind", req.Msg.GetSubjectKind().String(), "subject_id", grant.GetSubjectId(),
		"actor_id", p.ActorID().String())
	return connect.NewResponse(&ajsv1.GrantNamespaceRoleResponse{Grant: grant}), nil
}

// RevokeNamespaceRole deletes an OpenFGA role tuple in the caller's active namespace.
func (s *AccessServer) RevokeNamespaceRole(ctx context.Context, req *connect.Request[ajsv1.RevokeNamespaceRoleRequest]) (*connect.Response[ajsv1.RevokeNamespaceRoleResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.authorizer == nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("OpenFGA is not configured"))
	}
	role, ok := roleFromProto[req.Msg.GetRole()]
	if !ok {
		return nil, invalidArgument("invalid namespace role")
	}
	sub, subjectID, err := parseSubject(req.Msg.GetSubjectKind(), req.Msg.GetSubjectId())
	if err != nil {
		return nil, err
	}
	// Self-lockout guard: refuse to revoke an SSO admin's own admin role when
	// it is the last direct admin tuple on this namespace.
	if p.IsSession() && role == auth.RoleAdmin && sub == auth.UserSubject(p.UserID) {
		tuples, err := s.authorizer.ReadTuples(ctx, auth.NamespaceObject(p.NamespaceID))
		if err != nil {
			return nil, s.internalError(ctx, "read namespace access failed", err)
		}
		admins := 0
		for _, t := range tuples {
			if t.Relation == string(auth.RoleAdmin) {
				admins++
			}
		}
		if admins <= 1 {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("cannot revoke the last admin of the namespace"))
		}
	}

	tuple := auth.Tuple{User: sub, Relation: string(role), Object: auth.NamespaceObject(p.NamespaceID)}
	if err := s.authorizer.WriteTuples(ctx, nil, []auth.Tuple{tuple}); err != nil {
		return nil, s.internalError(ctx, "revoke namespace role failed", err)
	}
	s.logger.InfoContext(ctx, "namespace role revoked",
		"namespace_id", p.NamespaceID.String(), "role", string(role),
		"subject_kind", req.Msg.GetSubjectKind().String(), "subject_id", subjectID,
		"actor_id", p.ActorID().String())
	return connect.NewResponse(&ajsv1.RevokeNamespaceRoleResponse{}), nil
}

// DisableUser disables an SSO user and immediately revokes all of their sessions.
func (s *AccessServer) DisableUser(ctx context.Context, req *connect.Request[ajsv1.DisableUserRequest]) (*connect.Response[ajsv1.DisableUserResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	uid, err := uuid.Parse(req.Msg.GetUserId())
	if err != nil {
		return nil, invalidArgument("user_id must be a UUID")
	}
	if p.IsSession() && uid == p.UserID {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("cannot disable your own account"))
	}
	u, err := s.q.DisableUser(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("user")
	}
	if err != nil {
		return nil, s.internalError(ctx, "disable user failed", err)
	}
	if err := s.q.RevokeAllUserSessions(ctx, uid); err != nil {
		return nil, s.internalError(ctx, "revoke user sessions failed", err)
	}
	s.logger.InfoContext(ctx, "user disabled",
		"namespace_id", p.NamespaceID.String(), "user_id", uid.String(), "actor_id", p.ActorID().String())
	return connect.NewResponse(&ajsv1.DisableUserResponse{User: knownUserToProto(u)}), nil
}

func (s *AccessServer) resolveSubject(ctx context.Context, kind ajsv1.SubjectKind, rawID string, role auth.NamespaceRole) (string, *ajsv1.AccessGrant, error) {
	sub, cleanID, err := parseSubject(kind, rawID)
	if err != nil {
		return "", nil, err
	}
	if kind == ajsv1.SubjectKind_SUBJECT_KIND_GROUP {
		return sub, &ajsv1.AccessGrant{
			SubjectKind: kind, SubjectId: cleanID, DisplayName: cleanID, Role: roleToProto[role],
		}, nil
	}
	uid, _ := uuid.Parse(cleanID)
	u, err := s.q.GetUserByID(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, notFound("user")
	}
	if err != nil {
		return "", nil, s.internalError(ctx, "look up user failed", err)
	}
	return sub, &ajsv1.AccessGrant{
		SubjectKind: kind,
		SubjectId:   u.ID.String(),
		DisplayName: u.DisplayName,
		Email:       u.Email,
		Role:        roleToProto[role],
		Disabled:    u.DisabledAt.Valid,
	}, nil
}

func parseSubject(kind ajsv1.SubjectKind, rawID string) (string, string, error) {
	id := strings.TrimSpace(rawID)
	switch kind {
	case ajsv1.SubjectKind_SUBJECT_KIND_USER:
		uid, err := uuid.Parse(id)
		if err != nil {
			return "", "", invalidArgument("subject_id must be a user UUID")
		}
		return auth.UserSubject(uid), uid.String(), nil
	case ajsv1.SubjectKind_SUBJECT_KIND_GROUP:
		if !groupSlugRE.MatchString(id) {
			return "", "", invalidArgument("group subject_id must match %s", groupSlugRE)
		}
		return auth.GroupSubject(id), id, nil
	default:
		return "", "", invalidArgument("subject_kind must be user or group")
	}
}

func knownUserToProto(u db.User) *ajsv1.KnownUser {
	out := &ajsv1.KnownUser{
		Id:          u.ID.String(),
		DisplayName: u.DisplayName,
		Email:       u.Email,
		CreatedAt:   ts(u.CreatedAt),
	}
	if u.DisabledAt.Valid {
		out.DisabledAt = ts(u.DisabledAt.Time)
	}
	return out
}
