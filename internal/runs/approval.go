package runs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/serviceerror"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// ApprovalSignalName is the Temporal signal carrying approval decisions to a
// RunJob workflow. The workflow owns the outcome: the first decision for a
// waiting approval wins and every later one is ignored.
const ApprovalSignalName = "ajs.approval"

// Approval decisions.
const (
	DecisionApprove = "approve"
	DecisionReject  = "reject"
)

// Approval statuses stored in the index.
const (
	ApprovalWaiting   = "waiting"
	ApprovalApproved  = "approved"
	ApprovalRejected  = "rejected"
	ApprovalTimedOut  = "timed_out"
	ApprovalCancelled = "cancelled"
)

// Errors returned by Service.SubmitDecision.
var (
	ErrApprovalNotFound   = errors.New("approval not found")
	ErrApprovalNotWaiting = errors.New("approval is not waiting for a decision")
)

// Decider identifies who decided: an API token or SSO user's id and name,
// never a secret.
type Decider struct {
	TokenID string `json:"token_id,omitempty"`
	UserID  string `json:"user_id,omitempty"`
	Name    string `json:"name"`
}

// ApprovalSignal is the payload of ApprovalSignalName.
type ApprovalSignal struct {
	// RequestID is unique per API call; the workflow ignores duplicates.
	RequestID string `json:"request_id"`
	TaskID    string `json:"task_id"`
	// Decision is DecisionApprove or DecisionReject.
	Decision    string    `json:"decision"`
	Comment     string    `json:"comment,omitempty"`
	DecidedBy   Decider   `json:"decided_by"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Signal sends an approval decision to the workflow's current run.
func (l *TemporalLauncher) Signal(ctx context.Context, workflowID string, sig ApprovalSignal) error {
	if err := l.client.SignalWorkflow(ctx, workflowID, "", ApprovalSignalName, sig); err != nil {
		var nf *serviceerror.NotFound
		if errors.As(err, &nf) {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return fmt.Errorf("signal workflow: %w", err)
	}
	return nil
}

// SubmitDecision sends a decision for the approval task taskID of a run.
// The index is checked first only to answer quickly: the workflow decides
// which decision wins, so a nil error means "submitted", not "applied".
// It returns ErrRunNotFound, ErrApprovalNotFound or ErrApprovalNotWaiting,
// or ErrRunFinished when Temporal no longer runs the workflow.
func (s *Service) SubmitDecision(ctx context.Context, nsID, runID uuid.UUID, sig ApprovalSignal) error {
	run, err := s.q.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRunNotFound
	}
	if err != nil {
		return fmt.Errorf("get run: %w", err)
	}
	a, err := s.q.GetApproval(ctx, db.GetApprovalParams{NamespaceID: nsID, RunID: runID, TaskID: sig.TaskID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrApprovalNotFound
	}
	if err != nil {
		return fmt.Errorf("get approval: %w", err)
	}
	if a.Status != ApprovalWaiting || IsTerminal(run.Status) {
		return ErrApprovalNotWaiting
	}
	if err := s.launcher.Signal(ctx, run.WorkflowID, sig); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrRunFinished
		}
		return err
	}
	return nil
}
