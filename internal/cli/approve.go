package cli

import (
	"context"
	"strings"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const approveUsage = `usage: ajs approve RUN TASK [--comment TEXT] [--api URL] [--json]
  Approve an approval task that RUN is waiting on. Needs scope approve.
  Not available yet: the scheduler has no approval API (AJS-07).
`

const rejectUsage = `usage: ajs reject RUN TASK --reason TEXT [--api URL] [--json]
  Reject an approval task that RUN is waiting on, with a reason. Needs
  scope approve. Not available yet: the scheduler has no approval API
  (AJS-07).
`

// maxCommentLen bounds --comment and --reason, as the MCP tools do.
const maxCommentLen = 2000

func approveCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(approveUsage)
	comment := fs.String("comment", "", "comment recorded with the decision")
	pos, ok := c.parse(fs, args, 2)
	if !ok {
		return c.parseExit
	}
	if len(*comment) > maxCommentLen {
		return c.usageError("--comment is longer than %d characters", maxCommentLen)
	}
	return c.decide(ctx, pos[0], pos[1], "approve")
}

func rejectCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(rejectUsage)
	reason := fs.String("reason", "", "why the step is rejected")
	pos, ok := c.parse(fs, args, 2)
	if !ok {
		return c.parseExit
	}
	if strings.TrimSpace(*reason) == "" {
		return c.usageError("--reason is required and must not be blank")
	}
	if len(*reason) > maxCommentLen {
		return c.usageError("--reason is longer than %d characters", maxCommentLen)
	}
	return c.decide(ctx, pos[0], pos[1], "reject")
}

// decide checks the arguments and the token's scope approve, then reports
// that approvals are not available yet. When the approval API (AJS-07)
// exists, it should send the decision here.
func (c *cmdEnv) decide(ctx context.Context, run, task, verb string) int {
	if _, err := runArg(run); err != nil {
		return c.fail(err)
	}
	if strings.TrimSpace(task) == "" {
		return c.usageError("TASK must not be blank")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	if err := requireScope(ctx, cl, ajsv1.Scope_SCOPE_APPROVE); err != nil {
		return c.fail(err)
	}
	return c.fail(&cliError{
		code:    "not_available",
		message: verb + " is not available yet (AJS-07): the scheduler has no approval API in this version",
		exit:    exitFail,
	})
}

// requireScope asks the API who the caller is and checks that the token
// holds scope want (admin holds every scope). WhoAmI needs scope read, so
// a token without read is refused too.
func requireScope(ctx context.Context, cl *clients, want ajsv1.Scope) error {
	resp, err := cl.auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return &cliError{
			code:    "permission_denied",
			message: `token lacks scope "read": until approvals are in the API, ajs also needs scope read to check the token's scopes`,
			exit:    exitAuth,
		}
	}
	if err != nil {
		return err
	}
	for _, sc := range resp.Msg.GetScopes() {
		if sc == want || sc == ajsv1.Scope_SCOPE_ADMIN {
			return nil
		}
	}
	return &cliError{
		code:    "permission_denied",
		message: `token lacks scope "` + strings.ToLower(strings.TrimPrefix(want.String(), "SCOPE_")) + `"`,
		exit:    exitAuth,
	}
}
