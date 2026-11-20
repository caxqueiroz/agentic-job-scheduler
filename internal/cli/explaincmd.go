package cli

import (
	"context"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

const explainUsage = `usage: ajs explain RUN [--api URL] [--json]
  Explain why a run failed: the run error and, for each task whose last
  attempt failed, its classified error and attempt history, with suggested
  next steps. Secrets are redacted. Same answer as the MCP tool
  explain_failure.
`

func explainCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(explainUsage)
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	runID, err := runArg(pos[0])
	if err != nil {
		return c.fail(err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: runID}))
	if err != nil {
		return c.fail(err)
	}
	e := explain.FromProto(resp.Msg.GetRun(), resp.Msg.GetTaskRuns())
	if c.json {
		c.printJSON(e)
	} else {
		writeExplanation(c.stdout, e)
	}
	return exitOK
}
