package orchestrator

import (
	"context"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func TestSummarizeFailureWorkflow(t *testing.T) {
	tests := []struct {
		name    string
		in      runs.SummarizeInput
		act     func(context.Context, runs.SummarizeActivityInput) (runs.SummarizeResult, error)
		want    string
		wantErr string
		calls   int
	}{
		{
			name: "summary",
			in:   runs.SummarizeInput{TaskQueue: "explain-q", Explanation: `{"summary":"x"}`},
			act: func(_ context.Context, in runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
				return runs.SummarizeResult{Text: "short: " + in.Explanation, Provider: "stub"}, nil
			},
			want: `short: {"summary":"x"}`, calls: 1,
		},
		{
			name: "configuration errors are not retried",
			in:   runs.SummarizeInput{TaskQueue: "explain-q", Explanation: "{}"},
			act: func(context.Context, runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
				return runs.SummarizeResult{}, temporal.NewApplicationError("explainer: AJS_EXPLAIN_MODEL is required", "AgentConfigError")
			},
			wantErr: "AJS_EXPLAIN_MODEL is required", calls: 1,
		},
		{
			name: "other errors get one retry",
			in:   runs.SummarizeInput{TaskQueue: "explain-q", Explanation: "{}"},
			act: func(context.Context, runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
				return runs.SummarizeResult{}, temporal.NewApplicationError("provider: down", "ProviderError")
			},
			wantErr: "provider: down", calls: 2,
		},
		{
			name:    "bad input",
			in:      runs.SummarizeInput{},
			wantErr: "needs a task queue", calls: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var s testsuite.WorkflowTestSuite
			env := s.NewTestWorkflowEnvironment()
			Register(env, &Activities{})
			calls := 0
			act := tc.act
			if act == nil {
				act = func(context.Context, runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
					return runs.SummarizeResult{}, nil
				}
			}
			env.RegisterActivityWithOptions(func(ctx context.Context, in runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
				calls++
				if q := activity.GetInfo(ctx).TaskQueue; q != tc.in.TaskQueue {
					t.Errorf("task queue = %q", q)
				}
				return act(ctx, in)
			}, activity.RegisterOptions{Name: runs.SummarizeActivityName})
			env.ExecuteWorkflow(runs.SummarizeWorkflowName, tc.in)
			if !env.IsWorkflowCompleted() {
				t.Fatal("not completed")
			}
			err := env.GetWorkflowError()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
			} else {
				var res runs.SummarizeResult
				if err != nil || env.GetWorkflowResult(&res) != nil || res.Text != tc.want {
					t.Fatalf("res = %+v, err %v", res, err)
				}
			}
			if calls != tc.calls {
				t.Fatalf("activity calls = %d, want %d", calls, tc.calls)
			}
		})
	}
}
