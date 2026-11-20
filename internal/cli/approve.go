package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

const approveUsage = `usage: ajs approve RUN TASK [--comment TEXT] [--api URL] [--json]
  Approve an approval task that RUN is waiting on, then print who decided.
  Needs scope approve; reading the outcome also needs scope read.
`

const rejectUsage = `usage: ajs reject RUN TASK --reason TEXT [--api URL] [--json]
  Reject an approval task that RUN is waiting on, with a reason, then print
  who decided. Needs scope approve; reading the outcome also needs scope
  read.
`

// maxCommentLen bounds --comment and --reason, as the MCP tools do.
const maxCommentLen = 2000

// The run's workflow applies a decision after the API accepts it, so the
// commands poll the run for the outcome, every approvalPoll for at most
// approvalWait polls' worth of time. approvalWait also bounds the whole
// wait, reads included, so a stalled API cannot hold the command after
// the decision was accepted. A variable so tests can shorten it.
const approvalPoll = time.Second

var approvalWait = 30 * time.Second

// Decision statuses in decisionView besides the approval statuses.
const decisionSubmitted = "submitted"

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
	return c.decide(ctx, pos[0], pos[1], "approve", *comment)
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
	return c.decide(ctx, pos[0], pos[1], "reject", *reason)
}

// decisionView is the result of ajs approve and ajs reject.
type decisionView struct {
	RunID    string `json:"run_id"`
	TaskID   string `json:"task_id"`
	Decision string `json:"decision"`
	// Status is the approval's status (approved, rejected, timed_out,
	// cancelled), or submitted when the outcome is not known.
	Status    string `json:"status"`
	RequestID string `json:"request_id"`
	// Applied is true when this command's decision is the one applied.
	Applied          bool   `json:"applied"`
	DecidedBy        string `json:"decided_by,omitempty"`
	DecidedByTokenID string `json:"decided_by_token_id,omitempty"`
	DecidedAt        string `json:"decided_at,omitempty"`
	// AppliedRequestID is the request id of the decision applied, when it
	// is another one.
	AppliedRequestID string `json:"applied_request_id,omitempty"`
	OnTimeout        string `json:"on_timeout,omitempty"`
	Comment          string `json:"comment,omitempty"`
	Note             string `json:"note,omitempty"`
}

// decisionFromProto builds the view of our decision (verb, requestID) from
// the approval as the run recorded it; a nil approval means not known yet.
func decisionFromProto(runID, taskID, verb, requestID string, a *ajsv1.Approval) decisionView {
	v := decisionView{RunID: runID, TaskID: taskID, Decision: verb, Status: decisionSubmitted, RequestID: requestID}
	if a == nil || a.GetStatus() == ajsv1.ApprovalStatus_APPROVAL_STATUS_WAITING {
		return v
	}
	v.Status = explain.EnumName(a.GetStatus().String(), "APPROVAL_STATUS_")
	v.Applied = requestID != "" && a.GetRequestId() == requestID
	v.DecidedBy = a.GetDecidedBy()
	v.DecidedByTokenID = a.GetDecidedByTokenId()
	v.DecidedAt = explain.Timestamp(a.GetDecidedAt())
	v.OnTimeout = a.GetOnTimeout()
	v.Comment = a.GetComment()
	if !v.Applied {
		v.AppliedRequestID = a.GetRequestId()
	}
	return v
}

// decide sends the decision, then reads the run until the approval shows
// an outcome. Comments are never logged.
func (c *cmdEnv) decide(ctx context.Context, run, task, verb, comment string) int {
	runID, err := runArg(run)
	if err != nil {
		return c.fail(err)
	}
	if strings.TrimSpace(task) == "" {
		return c.usageError("TASK must not be blank")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	requestID, err := submitDecision(ctx, cl, runID, task, verb, comment)
	if err != nil {
		return c.fail(c.decisionError(ctx, cl, runID, task, err))
	}
	v, err := c.awaitDecision(ctx, cl, runID, task, verb, requestID)
	if err != nil {
		return c.fail(err)
	}
	c.printDecision(v)
	if v.Status != decisionSubmitted && !v.Applied {
		return c.fail(&cliError{code: "decision_lost", message: lostMessage(v), exit: exitFail})
	}
	return exitOK
}

func submitDecision(ctx context.Context, cl *clients, runID, task, verb, comment string) (string, error) {
	if verb == "approve" {
		resp, err := cl.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{RunId: runID, TaskId: task, Comment: comment}))
		if err != nil {
			return "", err
		}
		return resp.Msg.GetRequestId(), nil
	}
	resp, err := cl.runs.Reject(ctx, connect.NewRequest(&ajsv1.RejectRequest{RunId: runID, TaskId: task, Comment: comment}))
	if err != nil {
		return "", err
	}
	return resp.Msg.GetRequestId(), nil
}

// decisionError explains a refused decision. A missing scope names the
// scope; an approval that is not waiting names who decided, when the
// token may read the run.
func (c *cmdEnv) decisionError(ctx context.Context, cl *clients, runID, task string, err error) error {
	switch connect.CodeOf(err) {
	case connect.CodePermissionDenied:
		return &cliError{code: "permission_denied", message: `token lacks scope "approve"`, exit: exitAuth}
	case connect.CodeFailedPrecondition:
		msg := fmt.Sprintf("the approval for task %s of run %s is not waiting for a decision", task, runID)
		if a, lookErr := findApproval(ctx, cl, runID, task); lookErr == nil && a != nil &&
			a.GetStatus() != ajsv1.ApprovalStatus_APPROVAL_STATUS_WAITING {
			msg += ": " + outcomeText(decisionFromProto(runID, task, "", "", a))
		}
		return &cliError{code: "failed_precondition", message: msg, exit: exitFail}
	}
	return err
}

// awaitDecision polls the run until the approval of task is decided, the
// wait ends, or ctx is cancelled. Our decision was accepted, so ending
// without an outcome reports it as submitted. approvalWait bounds the
// whole wait, including reads that stall.
func (c *cmdEnv) awaitDecision(ctx context.Context, cl *clients, runID, task, verb, requestID string) (decisionView, error) {
	submitted := decisionFromProto(runID, task, verb, requestID, nil)
	waitCtx, cancel := context.WithTimeout(ctx, approvalWait)
	defer cancel()
	// notApplied reports the decision as submitted: the wait ran out, or it
	// was stopped (Ctrl-C, or the caller's context ended).
	notApplied := func() (decisionView, error) {
		if ctx.Err() != nil {
			submitted.Note = "stopped waiting; " + rerunNote
		} else {
			submitted.Note = "the run has not applied it yet; " + rerunNote
		}
		return submitted, nil
	}
	for polls := 0; ; polls++ {
		a, err := findApproval(waitCtx, cl, runID, task)
		switch {
		// Connect sends the deadline to the server, so a read cut by it may
		// fail as canceled or deadline_exceeded just before waitCtx
		// reports it. Either way the decision was submitted.
		case err != nil && (waitCtx.Err() != nil || cutShort(err)):
			return notApplied()
		case connect.CodeOf(err) == connect.CodePermissionDenied:
			submitted.Note = "reading the outcome needs scope read"
			return submitted, nil
		case err != nil:
			ce := toCLIError(err)
			return decisionView{}, &cliError{
				code:    ce.code,
				message: fmt.Sprintf("%s was submitted (request %s), but reading the outcome failed: %s", verb, requestID, ce.message),
				exit:    exitFail,
			}
		}
		if v := decisionFromProto(runID, task, verb, requestID, a); v.Status != decisionSubmitted {
			return v, nil
		}
		if polls >= int(approvalWait/approvalPoll) {
			submitted.Note = "the run has not applied it yet; " + rerunNote
			return submitted, nil
		}
		if err := c.env.Sleep(waitCtx, approvalPoll); err != nil {
			if waitCtx.Err() != nil && ctx.Err() == nil {
				return notApplied() // the deadline
			}
			submitted.Note = "stopped waiting; " + rerunNote // interrupted
			return submitted, nil
		}
	}
}

// cutShort reports whether a call ended because a deadline or cancellation
// stopped it.
func cutShort(err error) bool {
	code := connect.CodeOf(err)
	return code == connect.CodeDeadlineExceeded || code == connect.CodeCanceled
}

const rerunNote = "run the same command again later: once decided, it says who decided"

// findApproval returns the approval of task in the run, or nil.
func findApproval(ctx context.Context, cl *clients, runID, task string) (*ajsv1.Approval, error) {
	resp, err := cl.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: runID}))
	if err != nil {
		return nil, err
	}
	for _, a := range resp.Msg.GetApprovals() {
		if a.GetTaskId() == task {
			return a, nil
		}
	}
	return nil, nil
}

func (c *cmdEnv) printDecision(v decisionView) {
	if c.json {
		c.printJSON(v)
		return
	}
	writeDecision(c.stdout, v)
}

// outcomeText says what happened to an approval that is not waiting.
func outcomeText(v decisionView) string {
	switch v.Status {
	case "timed_out":
		return fmt.Sprintf("it timed out and its default outcome (%s) applied", orDash(v.OnTimeout))
	case "cancelled":
		return "the run stopped waiting for it"
	}
	s := fmt.Sprintf("already %s by %s", v.Status, orDash(v.DecidedBy))
	if v.DecidedAt != "" {
		s += " at " + humanTime(v.DecidedAt)
	}
	if id := v.AppliedRequestID; id != "" {
		s += " (request " + id + ")"
	}
	return s
}

func lostMessage(v decisionView) string {
	return fmt.Sprintf("%s was not applied: %s", v.Decision, outcomeText(v))
}

func writeDecision(w io.Writer, v decisionView) {
	switch {
	case v.Status == decisionSubmitted:
		_, _ = fmt.Fprintf(w, "Submitted %s for task %s of run %s (request %s).\n", v.Decision, v.TaskID, v.RunID, v.RequestID)
		if v.Note != "" {
			_, _ = fmt.Fprintf(w, "Outcome not known: %s.\n", v.Note)
		}
		return
	case v.Applied:
		verb := "Approved"
		if v.Status == "rejected" {
			verb = "Rejected"
		}
		_, _ = fmt.Fprintf(w, "%s task %s of run %s.\n", verb, v.TaskID, v.RunID)
	default:
		_, _ = fmt.Fprintf(w, "Task %s of run %s was not decided by this %s: %s.\n", v.TaskID, v.RunID, v.Decision, outcomeText(v))
	}
	if v.DecidedBy != "" || v.DecidedByTokenID != "" {
		_, _ = fmt.Fprintf(w, "Decided by: %s (token %s) at %s\n", orDash(v.DecidedBy), orDash(v.DecidedByTokenID), humanTime(v.DecidedAt))
	}
	if v.Comment != "" {
		_, _ = fmt.Fprintf(w, "Comment:    %s\n", oneLine(v.Comment))
	}
	_, _ = fmt.Fprintf(w, "Request:    %s\n", v.RequestID)
}
