package runs

import (
	"context"
	"errors"
	"fmt"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

// The failure summary workflow (registered by the orchestrator) and the
// activity it runs, served by the Python explainer (python -m ajs.explainer)
// with the deployment's AJS-07 language model provider.
const (
	SummarizeWorkflowName   = "ajs.SummarizeFailure"
	SummarizeActivityName   = "ajs.SummarizeFailure"
	DefaultExplainTaskQueue = "ajs-explain"
)

// SummarizeInput is the summary workflow's argument.
type SummarizeInput struct {
	// TaskQueue is the explainer's queue.
	TaskQueue string `json:"task_queue"`
	// Explanation is the redacted FailureExplanation as JSON (proto names).
	Explanation string `json:"explanation"`
}

// SummarizeActivityInput is the explainer activity's payload.
type SummarizeActivityInput struct {
	Explanation string `json:"explanation"`
}

// SummarizeResult is what the explainer returns.
type SummarizeResult struct {
	Text         string `json:"text"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	Refused      bool   `json:"refused"`
}

// Summarizer makes failure summaries. The Temporal launcher implements it.
type Summarizer interface {
	SummarizeFailure(ctx context.Context, workflowID string, in SummarizeInput) (SummarizeResult, error)
}

var _ Summarizer = (*TemporalLauncher)(nil)

// SummarizeFailure runs the summary workflow and waits for its result (ctx
// bounds the wait). The workflow ID is derived from the explanation, so
// concurrent callers share one model call, and a finished summary is read
// back instead of asking the model again.
func (l *TemporalLauncher) SummarizeFailure(ctx context.Context, workflowID string, in SummarizeInput) (SummarizeResult, error) {
	opts := client.StartWorkflowOptions{
		ID:                       workflowID,
		TaskQueue:                l.taskQueue,
		WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
		WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
	}
	run, err := l.client.ExecuteWorkflow(ctx, opts, SummarizeWorkflowName, in)
	if err != nil {
		var started *serviceerror.WorkflowExecutionAlreadyStarted
		if !errors.As(err, &started) {
			return SummarizeResult{}, fmt.Errorf("start summary workflow: %w", err)
		}
		run = l.client.GetWorkflow(ctx, workflowID, "")
	}
	var res SummarizeResult
	if err := run.Get(ctx, &res); err != nil {
		return SummarizeResult{}, fmt.Errorf("summary workflow: %w", err)
	}
	return res, nil
}
