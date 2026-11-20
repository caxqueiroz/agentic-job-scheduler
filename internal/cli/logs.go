package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const logsUsage = `usage: ajs logs RUN [--task ID] [--item N] [--attempt N] [--follow [--poll D]] [--api URL] [--json]
  Print the log lines of a run's tasks, grouped by task, item and attempt.
  --json prints one JSON object per line.

  --task     only lines of this task
  --item     only lines of this fan-out item (needs --task)
  --attempt  only lines of this attempt (default: every attempt)
  --follow   keep printing new lines until the run ends
  --poll     time between checks while following (default 2s)
`

// logPageSize is the page size of ListTaskLogs calls.
const logPageSize = 500

func logsCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(logsUsage)
	task := fs.String("task", "", "task ID")
	item := fs.Int("item", -1, "fan-out item")
	attempt := fs.Int("attempt", 0, "attempt")
	follow := fs.Bool("follow", false, "follow until the run ends")
	poll := fs.Duration("poll", 2*time.Second, "time between checks")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	runID, err := runArg(pos[0])
	if err != nil {
		return c.fail(err)
	}
	if *item >= 0 && *task == "" {
		return c.usageError("--item needs --task")
	}
	if *item > 1<<31-1 || *attempt < 0 || *attempt > 1<<31-1 {
		return c.usageError("--item and --attempt must be small non-negative numbers")
	}
	if *poll <= 0 {
		return c.usageError("--poll must be positive")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	req := &ajsv1.ListTaskLogsRequest{RunId: runID, TaskId: *task, Attempt: int32(*attempt), PageSize: logPageSize}
	if *item >= 0 {
		i := int32(*item)
		req.ItemIndex = &i
	}
	seen := map[string]bool{}
	for {
		// Read the status before the lines, so lines written before the run
		// ended are all printed by the last pass.
		done := true
		if *follow {
			resp, err := cl.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: runID}))
			if err != nil {
				return c.failUnlessStopped(ctx, err)
			}
			done = terminal(resp.Msg.GetRun().GetStatus())
		}
		if err := c.printNewLogs(ctx, cl, req, seen); err != nil {
			return c.failUnlessStopped(ctx, err)
		}
		if done {
			return exitOK
		}
		if err := c.env.Sleep(ctx, *poll); err != nil {
			return exitOK
		}
	}
}

// failUnlessStopped ends a follow quietly when the user stopped it.
func (c *cmdEnv) failUnlessStopped(ctx context.Context, err error) int {
	if ctx.Err() != nil {
		return exitOK
	}
	return c.fail(err)
}

// printNewLogs pages through the logs and prints lines not printed before.
// The API orders lines by task, item, attempt and seq, so new lines can
// appear before old ones: every pass reads every page.
func (c *cmdEnv) printNewLogs(ctx context.Context, cl *clients, req *ajsv1.ListTaskLogsRequest, seen map[string]bool) error {
	req.PageToken = ""
	for {
		resp, err := cl.runs.ListTaskLogs(ctx, connect.NewRequest(req))
		if err != nil {
			return err
		}
		for _, l := range resp.Msg.GetLogs() {
			key := fmt.Sprintf("%s\x00%d\x00%d", l.GetTaskRowId(), l.GetAttempt(), l.GetLine().GetSeq())
			if seen[key] {
				continue
			}
			seen[key] = true
			v := logFromProto(l)
			if c.json {
				b, err := json.Marshal(v)
				if err != nil {
					return fmt.Errorf("encode log line: %w", err)
				}
				_, _ = fmt.Fprintf(c.stdout, "%s\n", b)
			} else {
				writeLog(c.stdout, v)
			}
		}
		if resp.Msg.GetNextPageToken() == "" {
			return nil
		}
		req.PageToken = resp.Msg.GetNextPageToken()
	}
}
