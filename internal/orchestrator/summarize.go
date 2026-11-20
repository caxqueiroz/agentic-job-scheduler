package orchestrator

import (
	"errors"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// summarizeOptions bound one failure summary: the model gets a minute and
// one retry. A configuration error never gets better by retrying.
var summarizeOptions = workflow.ActivityOptions{
	StartToCloseTimeout: time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		InitialInterval:        time.Second,
		MaximumAttempts:        2,
		NonRetryableErrorTypes: []string{"AgentConfigError", "InvalidInput"},
	},
}

// SummarizeFailure asks the Python explainer for a language model summary
// of a redacted failure explanation. Registered as
// runs.SummarizeWorkflowName; the API starts it only when summaries are
// enabled.
func SummarizeFailure(ctx workflow.Context, in runs.SummarizeInput) (runs.SummarizeResult, error) {
	if in.TaskQueue == "" || in.Explanation == "" {
		return runs.SummarizeResult{}, temporal.NewNonRetryableApplicationError(
			"summary input needs a task queue and an explanation", "InvalidInput", nil)
	}
	opts := summarizeOptions
	opts.TaskQueue = in.TaskQueue
	actx := workflow.WithActivityOptions(ctx, opts)
	var res runs.SummarizeResult
	err := workflow.ExecuteActivity(actx, runs.SummarizeActivityName,
		runs.SummarizeActivityInput{Explanation: in.Explanation}).Get(ctx, &res)
	if err != nil {
		var app *temporal.ApplicationError
		if errors.As(err, &app) {
			return runs.SummarizeResult{}, temporal.NewNonRetryableApplicationError(app.Message(), app.Type(), nil)
		}
		return runs.SummarizeResult{}, err
	}
	return res, nil
}
