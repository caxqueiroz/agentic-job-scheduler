package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

const runUsage = `usage: ajs run JOB [--version N] [--input FILE|JSON|-] [--wait [--poll D] [--timeout D]] [--api URL] [--json]
  Start a run of JOB (the latest version unless --version is given).

  --input    run inputs: a JSON object, a file holding one, or - for stdin
  --wait     follow the run until it ends; exit 1 if it failed or was
             cancelled. Stopping the wait (Ctrl-C, --timeout) leaves the
             run going.
  --poll     time between status checks while waiting (default 2s)
  --timeout  stop waiting after this long (default: no limit)
`

const runsUsage = `usage: ajs runs [--job NAME] [--status S,...] [--late] [--limit N] [--page-token T] [--api URL] [--json]
  List runs, newest first. Statuses: pending, running, cancelling,
  succeeded, failed, cancelled. --limit is 1 to 500 (default 20).
  --late     only runs that went past their job's late_after
`

const statusUsage = `usage: ajs status RUN [--api URL] [--json]
  Show a run and every attempt of its tasks.
`

const cancelUsage = `usage: ajs cancel RUN [--api URL] [--json]
  Ask the scheduler to cancel a run. The run ends as cancelled once
  Temporal confirms it.
`

const retryUsage = `usage: ajs retry RUN [--from TASK] [--wait [--poll D] [--timeout D]] [--api URL] [--json]
  Start a new run that retries a failed or cancelled run, with the same
  job version and inputs.
  --from     start again from this task: the tasks that succeeded
             upstream of it are reused (see ajs explain). Without it the
             whole job runs again.
  --wait     follow the new run until it ends; exit 1 if it failed or was
             cancelled. Stopping the wait (Ctrl-C, --timeout) leaves the
             run going.
  --poll     time between status checks while waiting (default 2s)
  --timeout  stop waiting after this long (default: no limit)
`

// maxInputBytes bounds --input.
const maxInputBytes = 4 << 20

var runStatuses = map[string]ajsv1.RunStatus{
	"pending":    ajsv1.RunStatus_RUN_STATUS_PENDING,
	"running":    ajsv1.RunStatus_RUN_STATUS_RUNNING,
	"cancelling": ajsv1.RunStatus_RUN_STATUS_CANCELLING,
	"succeeded":  ajsv1.RunStatus_RUN_STATUS_SUCCEEDED,
	"failed":     ajsv1.RunStatus_RUN_STATUS_FAILED,
	"cancelled":  ajsv1.RunStatus_RUN_STATUS_CANCELLED,
}

func terminal(s ajsv1.RunStatus) bool {
	switch s {
	case ajsv1.RunStatus_RUN_STATUS_SUCCEEDED, ajsv1.RunStatus_RUN_STATUS_FAILED, ajsv1.RunStatus_RUN_STATUS_CANCELLED:
		return true
	}
	return false
}

func runCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(runUsage)
	ver := fs.Int("version", 0, "job version (0: latest)")
	input := fs.String("input", "", "run inputs")
	wait := fs.Bool("wait", false, "follow the run until it ends")
	poll := fs.Duration("poll", 2*time.Second, "time between status checks")
	timeout := fs.Duration("timeout", 0, "stop waiting after this long")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	if *ver < 0 || *ver > 1<<31-1 {
		return c.usageError("--version must be a positive number")
	}
	if *poll <= 0 {
		return c.usageError("--poll must be positive")
	}
	if *timeout < 0 {
		return c.usageError("--timeout must not be negative")
	}
	inputs, err := parseInputs(*input, c.env.Stdin)
	if err != nil {
		return c.fail(err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: pos[0], Version: int32(*ver), Inputs: inputs, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_MANUAL,
	}))
	if err != nil {
		return c.fail(err)
	}
	run := resp.Msg.GetRun()
	if !*wait {
		if c.json {
			c.printJSON(runFromProto(run))
		} else {
			_, _ = fmt.Fprintf(c.stdout, "Started run %s of %s version %d (%s).\n",
				run.GetId(), run.GetJobName(), run.GetJobVersion(), runFromProto(run).Status)
		}
		return exitOK
	}
	if !c.json {
		_, _ = fmt.Fprintf(c.stderr, "Started run %s of %s version %d; waiting for it to end.\n",
			run.GetId(), run.GetJobName(), run.GetJobVersion())
	}
	return c.waitRun(ctx, cl, run.GetId(), *poll, *timeout)
}

// waitRun polls a run until it ends and prints its final status. The exit
// code is 0 only for a succeeded run.
func (c *cmdEnv) waitRun(ctx context.Context, cl *clients, runID string, poll, timeout time.Duration) int {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	last := ajsv1.RunStatus_RUN_STATUS_UNSPECIFIED
	for {
		resp, err := cl.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: runID}))
		if err != nil {
			if ctx.Err() != nil {
				return c.stoppedWaiting(runID, last)
			}
			return c.fail(err)
		}
		st := resp.Msg.GetRun().GetStatus()
		if st != last && !c.json {
			_, _ = fmt.Fprintf(c.stderr, "%s: %s\n", runID, explain.EnumName(st.String(), "RUN_STATUS_"))
		}
		last = st
		if terminal(st) {
			view := statusFromProto(resp.Msg.GetRun(), resp.Msg.GetTaskRuns(), resp.Msg.GetUsage())
			if c.json {
				c.printJSON(view)
			} else {
				writeStatus(c.stdout, view)
				if st == ajsv1.RunStatus_RUN_STATUS_FAILED {
					_, _ = fmt.Fprintf(c.stdout, "\n%s\nRun ajs explain %s for details.\n",
						explain.FromProto(resp.Msg.GetRun(), resp.Msg.GetTaskRuns()).Summary, runID)
				}
			}
			if st == ajsv1.RunStatus_RUN_STATUS_SUCCEEDED {
				return exitOK
			}
			return exitFail
		}
		if err := c.env.Sleep(ctx, poll); err != nil {
			return c.stoppedWaiting(runID, last)
		}
	}
}

func (c *cmdEnv) stoppedWaiting(runID string, last ajsv1.RunStatus) int {
	return c.fail(&cliError{
		code: "deadline_exceeded",
		message: fmt.Sprintf("stopped waiting for run %s while it was %s; the run goes on (ajs status %s)",
			runID, explain.EnumName(last.String(), "RUN_STATUS_"), runID),
		exit: exitFail,
	})
}

// parseInputs reads --input: "" means no inputs, "-" stdin, a value
// starting with "{" inline JSON, anything else a file.
func parseInputs(v string, stdin io.Reader) (*structpb.Struct, error) {
	var data []byte
	switch {
	case v == "":
		return nil, nil
	case v == "-":
		b, err := io.ReadAll(io.LimitReader(stdin, maxInputBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read inputs from stdin: %w", err)
		}
		data = b
	case strings.HasPrefix(strings.TrimSpace(v), "{"):
		data = []byte(v)
	default:
		f, err := os.Open(v)
		if errors.Is(err, os.ErrNotExist) {
			return nil, usageErr("--input %q is neither a JSON object nor an existing file", v)
		}
		if err != nil {
			return nil, usageErr("--input: %v", err)
		}
		defer func() { _ = f.Close() }()
		b, err := io.ReadAll(io.LimitReader(f, maxInputBytes+1))
		if err != nil {
			return nil, usageErr("--input: %v", err)
		}
		data = b
	}
	if len(data) > maxInputBytes {
		return nil, usageErr("--input is larger than 4 MiB")
	}
	var s structpb.Struct
	if err := protojson.Unmarshal(data, &s); err != nil {
		return nil, usageErr("--input must be a JSON object: %v", err)
	}
	return &s, nil
}

func runsCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(runsUsage)
	job := fs.String("job", "", "only runs of this job")
	statuses := fs.String("status", "", "only runs with these statuses")
	late := fs.Bool("late", false, "only runs that went past their job's late_after")
	limit := fs.Int("limit", 20, "runs to list")
	pageToken := fs.String("page-token", "", "page token from a previous call")
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	if *limit < 1 || *limit > 500 {
		return c.usageError("--limit must be 1 to 500")
	}
	req := &ajsv1.ListRunsRequest{JobName: *job, PageSize: int32(*limit), PageToken: *pageToken, Late: *late}
	for s := range strings.SplitSeq(*statuses, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		st, ok := runStatuses[s]
		if !ok {
			return c.usageError("unknown status %q", s)
		}
		req.Statuses = append(req.Statuses, st)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.runs.ListRuns(ctx, connect.NewRequest(req))
	if err != nil {
		return c.fail(err)
	}
	view := runsView{Runs: make([]runView, 0, len(resp.Msg.GetRuns())), NextPageToken: resp.Msg.GetNextPageToken()}
	for _, r := range resp.Msg.GetRuns() {
		view.Runs = append(view.Runs, runFromProto(r))
	}
	if c.json {
		c.printJSON(view)
	} else {
		writeRuns(c.stdout, view)
	}
	return exitOK
}

// runArg parses a run ID argument.
func runArg(s string) (string, error) {
	if _, err := uuid.Parse(s); err != nil {
		return "", usageErr("run ID %q is not a UUID", s)
	}
	return s, nil
}

func statusCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(statusUsage)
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
	view := statusFromProto(resp.Msg.GetRun(), resp.Msg.GetTaskRuns(), resp.Msg.GetUsage())
	view.setEventWaits(resp.Msg.GetEventWaits(), nil)
	if c.json {
		c.printJSON(view)
	} else {
		writeStatus(c.stdout, view)
	}
	return exitOK
}

func retryCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(retryUsage)
	from := fs.String("from", "", "task to start again from")
	wait := fs.Bool("wait", false, "follow the run until it ends")
	poll := fs.Duration("poll", 2*time.Second, "time between status checks")
	timeout := fs.Duration("timeout", 0, "stop waiting after this long")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	runID, err := runArg(pos[0])
	if err != nil {
		return c.fail(err)
	}
	if flagGiven(fs, "from") && strings.TrimSpace(*from) == "" {
		return c.usageError("--from must name a task")
	}
	if *poll <= 0 {
		return c.usageError("--poll must be positive")
	}
	if *timeout < 0 {
		return c.usageError("--timeout must not be negative")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.runs.RetryRun(ctx, connect.NewRequest(&ajsv1.RetryRunRequest{
		RunId: runID, FromTaskId: *from, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_MANUAL,
	}))
	if err != nil {
		return c.fail(err)
	}
	view := runFromProto(resp.Msg.GetRun())
	started := fmt.Sprintf("Started run %s of %s version %d as a retry of %s", view.RunID, view.JobName, view.JobVersion, retryOf(view))
	if !*wait {
		if c.json {
			c.printJSON(view)
		} else {
			_, _ = fmt.Fprintf(c.stdout, "%s (%s).\n", started, view.Status)
		}
		return exitOK
	}
	if !c.json {
		_, _ = fmt.Fprintf(c.stderr, "%s; waiting for it to end.\n", started)
	}
	return c.waitRun(ctx, cl, view.RunID, *poll, *timeout)
}

// flagGiven reports whether flag name was given on the command line.
func flagGiven(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

func cancelCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(cancelUsage)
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
	resp, err := cl.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: runID}))
	if err != nil {
		return c.fail(err)
	}
	view := runFromProto(resp.Msg.GetRun())
	if c.json {
		c.printJSON(view)
	} else {
		_, _ = fmt.Fprintf(c.stdout, "Cancel requested for run %s (now %s).\n", view.RunID, view.Status)
	}
	return exitOK
}
