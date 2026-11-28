// Package runs starts and cancels runs on Temporal and keeps the run index
// consistent when a call's outcome is unknown.
package runs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

// WorkflowName is the Temporal workflow type every run executes. The
// orchestrator (AJS-04) registers it.
const WorkflowName = "RunJob"

// DefaultTaskQueue is the orchestrator's task queue.
const DefaultTaskQueue = "ajs-orchestrator"

// Errors a Launcher returns, matched with errors.Is.
var (
	// ErrAlreadyStarted: a workflow with this ID exists, so the start was
	// accepted earlier. Treated as success.
	ErrAlreadyStarted = errors.New("workflow already started")
	// ErrRejected: Temporal refused the start; retrying will not help.
	ErrRejected = errors.New("workflow start rejected")
	// ErrNotFound: Temporal has no workflow with this ID.
	ErrNotFound = errors.New("workflow not found")
)

// WorkflowInput is the argument of the RunJob workflow.
type WorkflowInput struct {
	NamespaceID  string `json:"namespace_id"`
	RunID        string `json:"run_id"`
	JobVersionID string `json:"job_version_id"`
	// Trigger is "schedule" for workflows a Temporal Schedule starts; their
	// RunID is empty and the workflow records the run itself.
	Trigger string `json:"trigger,omitempty"`
}

// StartParams identify the workflow to start.
type StartParams struct {
	WorkflowID   string
	NamespaceID  uuid.UUID
	RunID        uuid.UUID
	JobVersionID uuid.UUID
}

// StartResult is what Temporal reported for an accepted start.
type StartResult struct {
	TemporalRunID string
}

// WorkflowInfo describes an existing workflow.
type WorkflowInfo struct {
	TemporalRunID string
	Running       bool
}

// Launcher talks to Temporal. Errors other than the sentinel ones above mean
// the outcome is unknown (timeouts, unavailable server).
type Launcher interface {
	Start(ctx context.Context, p StartParams) (StartResult, error)
	Describe(ctx context.Context, workflowID string) (WorkflowInfo, error)
	Cancel(ctx context.Context, workflowID string) error
	Signal(ctx context.Context, workflowID string, sig ApprovalSignal) error
	// SignalEvent delivers an external event to the workflow. NotFound is
	// ErrNotFound.
	SignalEvent(ctx context.Context, workflowID string, sig EventSignal) error
}

// TemporalLauncher implements Launcher with the Temporal Go SDK.
type TemporalLauncher struct {
	client    client.Client
	taskQueue string
}

var _ Launcher = (*TemporalLauncher)(nil)

// NewTemporalLauncher returns a launcher starting workflows on taskQueue.
func NewTemporalLauncher(c client.Client, taskQueue string) *TemporalLauncher {
	if taskQueue == "" {
		taskQueue = DefaultTaskQueue
	}
	return &TemporalLauncher{client: c, taskQueue: taskQueue}
}

// Start starts the RunJob workflow. The workflow ID is fixed per run, so
// repeating a start never creates a second workflow.
func (l *TemporalLauncher) Start(ctx context.Context, p StartParams) (StartResult, error) {
	opts := client.StartWorkflowOptions{
		ID:                                       p.WorkflowID,
		TaskQueue:                                l.taskQueue,
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowIDConflictPolicy:                 enumspb.WORKFLOW_ID_CONFLICT_POLICY_FAIL,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
	}
	in := WorkflowInput{
		NamespaceID:  p.NamespaceID.String(),
		RunID:        p.RunID.String(),
		JobVersionID: p.JobVersionID.String(),
	}
	run, err := l.client.ExecuteWorkflow(ctx, opts, WorkflowName, in)
	if err != nil {
		var started *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &started) {
			return StartResult{TemporalRunID: started.RunId}, fmt.Errorf("%w: %w", ErrAlreadyStarted, err)
		}
		return StartResult{}, ClassifyStartError(err)
	}
	return StartResult{TemporalRunID: run.GetRunID()}, nil
}

// ClassifyStartError marks errors that definitively reject a start with
// ErrRejected. Everything else stays ambiguous.
func ClassifyStartError(err error) error {
	var (
		invalid    *serviceerror.InvalidArgument
		nsNotFound *serviceerror.NamespaceNotFound
		nsInactive *serviceerror.NamespaceNotActive
		denied     *serviceerror.PermissionDenied
		precond    *serviceerror.FailedPrecondition
	)
	switch {
	case errors.As(err, &invalid), errors.As(err, &nsNotFound), errors.As(err, &nsInactive),
		errors.As(err, &denied), errors.As(err, &precond):
		return fmt.Errorf("%w: %w", ErrRejected, err)
	default:
		return fmt.Errorf("start workflow: %w", err)
	}
}

// Describe reports whether the workflow exists and is running.
func (l *TemporalLauncher) Describe(ctx context.Context, workflowID string) (WorkflowInfo, error) {
	desc, err := l.client.DescribeWorkflow(ctx, workflowID, "")
	if err != nil {
		var nf *serviceerror.NotFound
		if errors.As(err, &nf) {
			return WorkflowInfo{}, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return WorkflowInfo{}, fmt.Errorf("describe workflow: %w", err)
	}
	return WorkflowInfo{
		TemporalRunID: desc.WorkflowExecution.RunID,
		Running:       desc.Status == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
	}, nil
}

// Cancel requests cancellation of the workflow's current run.
func (l *TemporalLauncher) Cancel(ctx context.Context, workflowID string) error {
	if err := l.client.CancelWorkflow(ctx, workflowID, ""); err != nil {
		var nf *serviceerror.NotFound
		if errors.As(err, &nf) {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return fmt.Errorf("cancel workflow: %w", err)
	}
	return nil
}
