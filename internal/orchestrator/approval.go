package orchestrator

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Approval tasks run in the workflow itself: no activity, the task waits for
// the ajs.approval signal or its timeout. The workflow owns the decision; the
// approvals table is only an index of it.

const (
	// ActivityApproval writes the approvals index.
	ActivityApproval = "ajs.IndexApproval"
	// ErrTypeUnsupportedFanOut is the error type of an approval task that fans out.
	ErrTypeUnsupportedFanOut = "UnsupportedFanOut"
	// ErrTypeInvalidApproval is the error type of an approval task with an invalid config.
	ErrTypeInvalidApproval = "InvalidApprovalConfig"
	taskWaiting            = "waiting"
	// decidedByTimeout is the decided_by output of a timed-out approval.
	decidedByTimeout = "timeout"
)

// ApprovalUpdate is an index write for one approval step.
type ApprovalUpdate struct {
	NamespaceID string     `json:"namespace_id"`
	RunID       string     `json:"run_id"`
	TaskID      string     `json:"task_id"`
	Message     string     `json:"message"`
	Status      string     `json:"status"`
	OnTimeout   string     `json:"on_timeout"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RequestedAt time.Time  `json:"requested_at"`
	// DecidedBy is empty for a timeout or a cancellation.
	DecidedBy runs.Decider `json:"decided_by"`
	DecidedAt *time.Time   `json:"decided_at,omitempty"`
	Comment   string       `json:"comment,omitempty"`
	RequestID string       `json:"request_id,omitempty"`
}

// IndexApproval records an approval step. Only a waiting approval changes,
// so the first recorded outcome is kept.
func (a *Activities) IndexApproval(ctx context.Context, u ApprovalUpdate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return err
	}
	p := db.UpsertApprovalParams{
		NamespaceID: nsID, RunID: runID, TaskID: u.TaskID, Message: u.Message, Status: u.Status,
		OnTimeout: u.OnTimeout, ExpiresAt: timestamp(u.ExpiresAt), RequestedAt: u.RequestedAt,
		DecidedByName: text(u.DecidedBy.Name), DecidedAt: timestamp(u.DecidedAt),
		Comment: text(u.Comment), RequestID: text(u.RequestID),
	}
	if id, err := uuid.Parse(u.DecidedBy.TokenID); err == nil {
		p.DecidedByTokenID = &id
	}
	if id, err := uuid.Parse(u.DecidedBy.UserID); err == nil {
		p.DecidedByUserID = &id
	}
	if err := a.Index.UpsertApproval(ctx, p); err != nil {
		return fmt.Errorf("index approval: %w", err)
	}
	return nil
}

// approvalWait is an approval task waiting for a decision.
type approvalWait struct {
	id          string
	message     string
	onTimeout   string
	requested   time.Time
	expires     *time.Time
	timer       workflow.Future // nil without a timeout
	cancelTimer workflow.CancelFunc
}

// startApproval starts approval task id: index it waiting and arm its
// timeout. It counts as one in-flight item until it is decided.
func (r *runner) startApproval(id string, t *ajsv1.TaskSpec) {
	cfg := t.GetConfig().AsMap()
	onTimeout := runs.DecisionReject
	if v, ok := cfg["on_timeout"]; ok {
		s, _ := v.(string)
		if s != runs.DecisionApprove && s != runs.DecisionReject {
			r.failNow(id, temporal.NewNonRetryableApplicationError(
				`on_timeout must be "approve" or "reject"`, ErrTypeInvalidApproval, nil))
			return
		}
		onTimeout = s
	}
	message, _ := cfg["message"].(string)
	tr := r.fan[id]
	tr.next, tr.running = 1, 1
	tr.outs = make([]map[string]any, 1)
	r.inflight++
	now := workflow.Now(r.bg)
	w := &approvalWait{id: id, message: message, onTimeout: onTimeout, requested: now}
	if wait := t.GetTimeouts().GetApprovalWait().AsDuration(); wait > 0 {
		tctx, cancel := workflow.WithCancel(r.graphCtx)
		w.timer, w.cancelTimer = workflow.NewTimer(tctx, wait), cancel
		exp := now.Add(wait)
		w.expires = &exp
	}
	r.waiting = append(r.waiting, w)
	r.indexAttempt(r.bg, id, 1, taskWaiting, &now, nil, "", "")
	r.indexApproval(w, runs.ApprovalWaiting, runs.Decider{}, nil, "", "")
}

// addApprovalCases makes sel wake for approval signals and timeouts.
func (r *runner) addApprovalCases(sel workflow.Selector) {
	sel.AddReceive(r.approvals, func(c workflow.ReceiveChannel, _ bool) {
		var sig runs.ApprovalSignal
		c.Receive(r.bg, &sig)
		r.decide(sig)
	})
	for _, w := range r.waiting {
		if w.timer == nil {
			continue
		}
		sel.AddFuture(w.timer, func(f workflow.Future) {
			// A decision that arrived in the same workflow task as the
			// timer wins over the timeout.
			r.drainApprovals()
			if f.Get(r.bg, nil) != nil || !r.isWaiting(w) {
				return
			}
			approved := w.onTimeout == runs.DecisionApprove
			r.resolve(w, runs.ApprovalTimedOut, approved, runs.Decider{}, "", "")
		})
	}
}

// drainApprovals applies every decision already delivered.
func (r *runner) drainApprovals() {
	for {
		var sig runs.ApprovalSignal
		if !r.approvals.ReceiveAsync(&sig) {
			return
		}
		r.decide(sig)
	}
}

// decide applies a decision: the first one for a waiting approval wins.
// Decisions for unknown or no longer waiting tasks, duplicates and malformed
// decisions are ignored. Comments are never logged.
func (r *runner) decide(sig runs.ApprovalSignal) {
	logger := workflow.GetLogger(r.bg)
	if sig.RequestID != "" {
		if r.seenRequests[sig.RequestID] {
			logger.Info("duplicate approval decision ignored", "task_id", sig.TaskID, "request_id", sig.RequestID)
			return
		}
		r.seenRequests[sig.RequestID] = true
	}
	var w *approvalWait
	for _, c := range r.waiting {
		if c.id == sig.TaskID {
			w = c
			break
		}
	}
	if w == nil || r.shuttingDown {
		logger.Info("approval decision for a task that is not waiting ignored",
			"task_id", sig.TaskID, "request_id", sig.RequestID)
		return
	}
	switch sig.Decision {
	case runs.DecisionApprove:
		r.resolve(w, runs.ApprovalApproved, true, sig.DecidedBy, sig.Comment, sig.RequestID)
	case runs.DecisionReject:
		r.resolve(w, runs.ApprovalRejected, false, sig.DecidedBy, sig.Comment, sig.RequestID)
	default:
		logger.Warn("approval decision with an unknown decision ignored",
			"task_id", sig.TaskID, "request_id", sig.RequestID)
	}
}

func (r *runner) isWaiting(w *approvalWait) bool {
	for _, c := range r.waiting {
		if c == w {
			return true
		}
	}
	return false
}

func (r *runner) stopWaiting(w *approvalWait) {
	for i, c := range r.waiting {
		if c == w {
			r.waiting = append(r.waiting[:i:i], r.waiting[i+1:]...)
			break
		}
	}
	if w.cancelTimer != nil {
		w.cancelTimer()
	}
}

// resolve ends a waiting approval with a decision (or its timeout). The
// task succeeds either way; its outputs say what was decided.
func (r *runner) resolve(w *approvalWait, status string, approved bool, by runs.Decider, comment, requestID string) {
	r.stopWaiting(w)
	now := workflow.Now(r.bg)
	r.indexApproval(w, status, by, &now, comment, requestID)
	decidedBy := by.Name
	if status == runs.ApprovalTimedOut {
		decidedBy = decidedByTimeout
	}
	out := map[string]any{
		"approved":   approved,
		"comment":    comment,
		"decided_by": decidedBy,
		"decided_at": now.UTC().Format(time.RFC3339Nano),
	}
	r.indexSucceeded(r.bg, w.id, 1, w.requested, now, out, nil)
	r.handle(itemResult{taskID: w.id, index: -1, outputs: out})
}

// cancelApprovals ends every waiting approval as cancelled (shutdown).
func (r *runner) cancelApprovals() {
	for len(r.waiting) > 0 {
		w := r.waiting[0]
		r.stopWaiting(w)
		now := workflow.Now(r.bg)
		r.indexApproval(w, runs.ApprovalCancelled, runs.Decider{}, &now, "", "")
		r.indexEnded(r.bg, w.id, 1, taskCancelled, w.requested, now, nil, nil)
		r.handle(itemResult{taskID: w.id, index: -1, cancelled: true})
	}
}

func (r *runner) indexApproval(w *approvalWait, status string, by runs.Decider, at *time.Time, comment, requestID string) {
	r.local(r.bg, ActivityApproval, ApprovalUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: w.id, Message: w.message,
		Status: status, OnTimeout: w.onTimeout, ExpiresAt: w.expires, RequestedAt: w.requested,
		DecidedBy: by, DecidedAt: at, Comment: comment, RequestID: requestID,
	})
}
