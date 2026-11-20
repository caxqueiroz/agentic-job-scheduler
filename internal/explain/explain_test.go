package explain

import (
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

func TestBuild(t *testing.T) {
	tests := []struct {
		name     string
		run      Run
		attempts []Attempt
		failed   []string
		summary  string
	}{
		{
			name:    "succeeded",
			run:     Run{Status: "succeeded"},
			summary: "The run did not fail: it succeeded.",
		},
		{
			name:    "cancelled",
			run:     Run{Status: "cancelled"},
			summary: "The run did not fail: it cancelled.",
		},
		{
			name:    "running",
			run:     Run{Status: "running"},
			summary: "The run has not failed: it is running.",
		},
		{
			name: "retry then success is not a failure",
			run:  Run{Status: "failed", Error: "task b failed"},
			attempts: []Attempt{
				{TaskID: "a", Attempt: 1, Status: "failed", Error: "flaky"},
				{TaskID: "a", Attempt: 2, Status: "succeeded"},
				{TaskID: "b", Attempt: 1, Status: "failed", Error: "tool returned 500"},
			},
			failed:  []string{"b"},
			summary: "Task b failed after 1 attempt(s): tool returned 500.",
		},
		{
			name: "several failed tasks",
			run:  Run{Status: "failed"},
			attempts: []Attempt{
				{TaskID: "x[0]", Attempt: 1, Status: "failed", Error: "e0"},
				{TaskID: "x[1]", Attempt: 1, Status: "failed", Error: "e1"},
			},
			failed:  []string{"x[0]", "x[1]"},
			summary: "Task x[0] failed after 1 attempt(s): e0 (and 1 more failed task(s)).",
		},
		{
			name:    "run error only",
			run:     Run{Status: "failed", Error: "run timed out"},
			summary: "The run failed: run timed out",
		},
		{
			name:    "no error recorded",
			run:     Run{Status: "failed"},
			summary: "The run failed, and no task error was recorded.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Build(tc.run, tc.attempts)
			var ids []string
			for _, f := range got.FailedTasks {
				ids = append(ids, f.TaskID)
			}
			if fmt.Sprint(ids) != fmt.Sprint(tc.failed) || got.Summary != tc.summary || got.Source != SourceRawError {
				t.Fatalf("Build = %+v", got)
			}
			if got.FailedTasks == nil {
				t.Fatal("FailedTasks is nil; it must encode as []")
			}
		})
	}
}

func TestFromProto(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	got := FromProto(
		&ajsv1.Run{Id: "r1", JobName: "digest", Status: ajsv1.RunStatus_RUN_STATUS_FAILED, Error: "task fetch failed"},
		[]*ajsv1.TaskRun{
			{TaskId: "fetch", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED, Error: "rate limited", FinishedAt: timestamppb.New(at)},
			{TaskId: "fetch", Attempt: 2, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED, Error: "timeout"},
		},
	)
	if got.RunID != "r1" || got.JobName != "digest" || got.Status != "failed" || got.RunError != "task fetch failed" {
		t.Fatalf("run fields = %+v", got)
	}
	if len(got.FailedTasks) != 1 || got.FailedTasks[0].Attempts != 2 || got.FailedTasks[0].LastError != "timeout" {
		t.Fatalf("failed tasks = %+v", got.FailedTasks)
	}
	if h := got.FailedTasks[0].History[0]; h.FinishedAt != "2026-01-02T03:04:05Z" || h.Status != "failed" {
		t.Fatalf("history[0] = %+v", h)
	}
}
