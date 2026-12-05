package cli

import (
	"context"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

const accessUsage = `usage: ajs access <subcommand> [flags]

subcommands:
  list                                  list OpenFGA role grants in the namespace
  grant  (--user UUID | --group SLUG) --role ROLE
  revoke (--user UUID | --group SLUG) --role ROLE
  disable USER_UUID                     disable a user and revoke their sessions

Roles: viewer, runner, approver, admin. Requires scope admin.
`

var protoRoles = map[auth.NamespaceRole]ajsv1.NamespaceRole{
	auth.RoleViewer:   ajsv1.NamespaceRole_NAMESPACE_ROLE_VIEWER,
	auth.RoleRunner:   ajsv1.NamespaceRole_NAMESPACE_ROLE_RUNNER,
	auth.RoleApprover: ajsv1.NamespaceRole_NAMESPACE_ROLE_APPROVER,
	auth.RoleAdmin:    ajsv1.NamespaceRole_NAMESPACE_ROLE_ADMIN,
}

var roleLabels = map[ajsv1.NamespaceRole]string{
	ajsv1.NamespaceRole_NAMESPACE_ROLE_VIEWER:   "viewer",
	ajsv1.NamespaceRole_NAMESPACE_ROLE_RUNNER:   "runner",
	ajsv1.NamespaceRole_NAMESPACE_ROLE_APPROVER: "approver",
	ajsv1.NamespaceRole_NAMESPACE_ROLE_ADMIN:    "admin",
}

func accessCmd(ctx context.Context, c *cmdEnv, args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprint(c.stdout, accessUsage)
		return exitOK
	}
	switch args[0] {
	case "list":
		return accessList(ctx, c, args[1:])
	case "grant":
		return accessMutate(ctx, c, args[1:], true)
	case "revoke":
		return accessMutate(ctx, c, args[1:], false)
	case "disable":
		return accessDisable(ctx, c, args[1:])
	default:
		return c.usageFailure(fmt.Sprintf("unknown access subcommand %q", args[0]))
	}
}

func accessList(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(accessUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.access.ListNamespaceAccess(ctx, connect.NewRequest(&ajsv1.ListNamespaceAccessRequest{}))
	if err != nil {
		return c.fail(err)
	}
	type grantView struct {
		Kind        string `json:"subject_kind"`
		ID          string `json:"subject_id"`
		DisplayName string `json:"display_name,omitempty"`
		Email       string `json:"email,omitempty"`
		Role        string `json:"role"`
		Disabled    bool   `json:"disabled,omitempty"`
	}
	views := make([]grantView, 0, len(resp.Msg.GetGrants()))
	for _, g := range resp.Msg.GetGrants() {
		kind := "user"
		if g.GetSubjectKind() == ajsv1.SubjectKind_SUBJECT_KIND_GROUP {
			kind = "group"
		}
		views = append(views, grantView{
			Kind:        kind,
			ID:          g.GetSubjectId(),
			DisplayName: g.GetDisplayName(),
			Email:       g.GetEmail(),
			Role:        roleLabels[g.GetRole()],
			Disabled:    g.GetDisabled(),
		})
	}
	if c.json {
		c.printJSON(map[string]any{"namespace": resp.Msg.GetNamespace(), "grants": views})
		return exitOK
	}
	if len(views) == 0 {
		_, _ = fmt.Fprintf(c.stdout, "No OpenFGA grants in namespace %s.\n", resp.Msg.GetNamespace())
		return exitOK
	}
	for _, v := range views {
		label := v.ID
		if v.Email != "" {
			label = fmt.Sprintf("%s (%s)", v.Email, v.ID)
		}
		_, _ = fmt.Fprintf(c.stdout, "%-5s  %-8s  %s\n", v.Kind, v.Role, label)
	}
	return exitOK
}

func accessMutate(ctx context.Context, c *cmdEnv, args []string, grant bool) int {
	fs := c.flags(accessUsage)
	userID := fs.String("user", "", "user UUID")
	groupID := fs.String("group", "", "group slug")
	roleStr := fs.String("role", "", "role: viewer, runner, approver, admin")
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	var (
		kind ajsv1.SubjectKind
		sub  string
	)
	switch {
	case *userID != "" && *groupID != "":
		return c.usageFailure("pass either --user or --group, not both")
	case *userID != "":
		kind, sub = ajsv1.SubjectKind_SUBJECT_KIND_USER, strings.TrimSpace(*userID)
	case *groupID != "":
		kind, sub = ajsv1.SubjectKind_SUBJECT_KIND_GROUP, strings.TrimSpace(*groupID)
	default:
		return c.usageFailure("--user or --group is required")
	}
	role, err := auth.ParseNamespaceRole(strings.TrimSpace(*roleStr))
	if err != nil {
		return c.usageFailure(err.Error())
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	if grant {
		if _, err := cl.access.GrantNamespaceRole(ctx, connect.NewRequest(&ajsv1.GrantNamespaceRoleRequest{
			SubjectKind: kind, SubjectId: sub, Role: protoRoles[role],
		})); err != nil {
			return c.fail(err)
		}
		if c.json {
			c.printJSON(map[string]string{"action": "grant", "subject_id": sub, "role": string(role)})
			return exitOK
		}
		_, _ = fmt.Fprintf(c.stdout, "Granted %s to %s.\n", role, sub)
		return exitOK
	}
	if _, err := cl.access.RevokeNamespaceRole(ctx, connect.NewRequest(&ajsv1.RevokeNamespaceRoleRequest{
		SubjectKind: kind, SubjectId: sub, Role: protoRoles[role],
	})); err != nil {
		return c.fail(err)
	}
	if c.json {
		c.printJSON(map[string]string{"action": "revoke", "subject_id": sub, "role": string(role)})
		return exitOK
	}
	_, _ = fmt.Fprintf(c.stdout, "Revoked %s from %s.\n", role, sub)
	return exitOK
}

func accessDisable(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(accessUsage)
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.access.DisableUser(ctx, connect.NewRequest(&ajsv1.DisableUserRequest{UserId: pos[0]}))
	if err != nil {
		return c.fail(err)
	}
	if c.json {
		c.printJSON(map[string]string{"user_id": resp.Msg.GetUser().GetId(), "status": "disabled"})
		return exitOK
	}
	_, _ = fmt.Fprintf(c.stdout, "Disabled user %s and revoked active sessions.\n", resp.Msg.GetUser().GetId())
	return exitOK
}
