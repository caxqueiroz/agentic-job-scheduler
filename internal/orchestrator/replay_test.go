package orchestrator

import (
	"path/filepath"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
)

// replayShapes are the histories that must exist: each graph shape the
// workflow supports. Record them again with
//
//	go test ./internal/orchestrator -run TestDevServer -args -record-histories
//
// after a change to RunJob, and keep the old ones in a subdirectory if they
// describe runs that may still be in flight.
var replayShapes = []string{
	"linear", "fan_out_in", "conditional", "retry_then_success", "retry_then_failure",
	"task_timeout", "run_timeout", "cancel", "required_failure", "optional_failure", "scheduled",
	"scheduled_cancel_during_create", "scheduled_create_failed", "approval", "retry_from_task", "summarize_failure",
	"event_wait", "late_run",
}

// TestReplayRecordedHistories replays histories recorded on a real Temporal
// server. A non-deterministic change to RunJob fails here.
func TestReplayRecordedHistories(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(historiesDir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, f := range files {
		have[strings.TrimSuffix(filepath.Base(f), ".json")] = true
	}
	for _, name := range replayShapes {
		if !have[name] {
			t.Errorf("missing recorded history %s.json", name)
		}
	}
	// Histories of earlier RunJob versions, kept while their runs may be in
	// flight: v1 is from before task outputs were written to the index.
	older, err := filepath.Glob(filepath.Join(historiesDir, "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The tracing interceptor the orchestrator runs with must not change
	// what RunJob does, including for histories recorded without it.
	tr, err := telemetry.NewTemporalTracing(sdktrace.NewTracerProvider())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, older...) {
		rel, err := filepath.Rel(historiesDir, f)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(rel, func(t *testing.T) {
			r, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{
				Interceptors: []interceptor.WorkerInterceptor{tr},
			})
			if err != nil {
				t.Fatal(err)
			}
			r.RegisterWorkflowWithOptions(RunJob, workflow.RegisterOptions{Name: runs.WorkflowName})
			r.RegisterWorkflowWithOptions(SummarizeFailure, workflow.RegisterOptions{Name: runs.SummarizeWorkflowName})
			if err := r.ReplayWorkflowHistoryFromJSONFile(quietLogger(), f); err != nil {
				t.Fatalf("replay: %v", err)
			}
		})
	}
}
