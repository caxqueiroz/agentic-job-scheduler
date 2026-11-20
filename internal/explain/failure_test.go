package explain

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const (
	failed    = ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED
	succeeded = ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED
	skipped   = ajsv1.TaskRunStatus_TASK_RUN_STATUS_SKIPPED
)

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A diamond a -> (b, c) -> d -> e where d fails after a retry.
func diamond(t *testing.T) FailureInput {
	t.Helper()
	return FailureInput{
		Run: &ajsv1.Run{
			Id: "r1", JobName: "digest", JobVersion: 3, Status: ajsv1.RunStatus_RUN_STATUS_FAILED,
			Error:  "task d failed: tool search failed: token=synthetic-secret",
			Inputs: mustStruct(t, map[string]any{"topic": "cats", "api_key": "synthetic-key"}),
		},
		TaskRuns: []*ajsv1.TaskRun{
			{TaskId: "a", Attempt: 1, Status: succeeded, Outputs: mustStruct(t, map[string]any{"x": 1})},
			{TaskId: "c", Attempt: 1, Status: succeeded},
			{TaskId: "b", Attempt: 1, Status: failed, Error: "flaky", ErrorType: "ValueError"},
			{TaskId: "b", Attempt: 2, Status: succeeded},
			{TaskId: "opt", Attempt: 1, Status: failed, Error: "model said no", ErrorType: "ModelRefusal"},
			{TaskId: "d", Attempt: 2, Status: failed, Error: "search: rate limited (HTTP 429) Bearer abcdefghijk", ErrorType: "RateLimited"},
			{TaskId: "d", Attempt: 1, Status: failed, Error: "search: rate limited (HTTP 429)", ErrorType: "RateLimited"},
			{TaskId: "e", Attempt: 1, Status: skipped},
		},
		Upstream: map[string][]string{"a": nil, "b": {"a"}, "c": {"a"}, "d": {"b", "c"}, "e": {"d"}, "opt": nil},
		Optional: map[string]bool{"opt": true},
		Inputs: map[string]map[string]any{
			"d": {"query": "cats", "headers": map[string]any{"Authorization": "Bearer synthetic"}},
		},
		Logs: map[string][]*ajsv1.LogLine{
			"d": {{Seq: 0, Message: "calling search"}, {Seq: 1, Message: "using password=hunter2"}},
		},
	}
}

func TestFailureExplainsTheFailedTask(t *testing.T) {
	e := Failure(diamond(t))
	ft := e.GetFailedTask()
	if ft == nil || ft.GetTaskRowId() != "d" || ft.GetTaskId() != "d" || ft.ItemIndex != nil {
		t.Fatalf("failed task = %v", ft)
	}
	if e.GetClassification() != ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT || ft.GetClassification() != e.GetClassification() {
		t.Fatalf("classification = %v / %v", e.GetClassification(), ft.GetClassification())
	}
	if len(e.GetSuggestedSteps()) == 0 || len(ft.GetSuggestedSteps()) == 0 {
		t.Fatal("no suggested steps")
	}
	if got := e.GetPath(); !slices.Equal(got, []string{"a", "b", "d"}) {
		t.Fatalf("path = %v", got)
	}
	if ft.GetAttempts() != 2 || ft.GetHistory()[0].GetAttempt() != 1 || ft.GetHistory()[1].GetAttempt() != 2 {
		t.Fatalf("history = %v", ft.GetHistory())
	}
	if len(e.GetOtherFailedTasks()) != 1 || e.GetOtherFailedTasks()[0].GetTaskId() != "opt" ||
		e.GetOtherFailedTasks()[0].GetClassification() != ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL {
		t.Fatalf("other failed = %v", e.GetOtherFailedTasks())
	}
	if !strings.HasPrefix(e.GetSummary(), "Task d failed after 2 attempt(s), classified as rate limit: ") ||
		!strings.HasSuffix(e.GetSummary(), "(and 1 more failed task(s)).") {
		t.Fatalf("summary = %q", e.GetSummary())
	}
	if e.GetLlmSummaryStatus() != ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_DISABLED || e.GetJobVersion() != 3 {
		t.Fatalf("explanation = %v", e)
	}
}

func TestFailureRedactsEverything(t *testing.T) {
	e := Failure(diamond(t))
	text := e.String()
	for _, secret := range []string{"synthetic-secret", "synthetic-key", "abcdefghijk", "hunter2", "Bearer synthetic"} {
		if strings.Contains(text, secret) {
			t.Errorf("explanation holds %q", secret)
		}
	}
	ft := e.GetFailedTask()
	if ft.GetInputs().AsMap()["query"] != "cats" || e.GetRunInputs().AsMap()["topic"] != "cats" {
		t.Fatalf("non-secret inputs lost: %v %v", ft.GetInputs(), e.GetRunInputs())
	}
	if len(ft.GetLastLogs()) != 2 || ft.GetLastLogs()[0].GetMessage() != "calling search" {
		t.Fatalf("logs = %v", ft.GetLastLogs())
	}
	// The input is not changed.
	if diamond(t).Logs["d"][1].GetMessage() != "using password=hunter2" {
		t.Fatal("input changed")
	}
}

func TestFailureShapes(t *testing.T) {
	tests := []struct {
		name      string
		run       *ajsv1.Run
		taskRuns  []*ajsv1.TaskRun
		optional  map[string]bool
		wantClass ajsv1.FailureClass
		wantTask  string
		summary   string
	}{
		{
			name:      "run timeout with no failed task",
			run:       &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_FAILED, Error: "run timed out after 1m0s"},
			taskRuns:  []*ajsv1.TaskRun{{TaskId: "a", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_CANCELLED}},
			wantClass: ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,
			summary:   "The run failed (timeout): run timed out after 1m0s",
		},
		{
			name:      "cancelled",
			run:       &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_CANCELLED},
			wantClass: ajsv1.FailureClass_FAILURE_CLASS_CANCELLED,
			summary:   "The run was cancelled.",
		},
		{
			name:    "succeeded",
			run:     &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_SUCCEEDED},
			summary: "The run did not fail: it succeeded.",
		},
		{
			name:    "running",
			run:     &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_RUNNING},
			summary: "The run has not failed: it is running.",
		},
		{
			name: "fan-out item named by the run error",
			run:  &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_FAILED, Error: "task fetch[1] failed: boom"},
			taskRuns: []*ajsv1.TaskRun{
				{TaskId: "fetch[0]", Attempt: 1, Status: failed, Error: "other", ErrorType: "ToolError"},
				{TaskId: "fetch[1]", Attempt: 1, Status: failed, Error: "boom", ErrorType: "KeyError"},
			},
			wantClass: ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION,
			wantTask:  "fetch[1]",
		},
		{
			// An optional task failed, then another branch hit the run
			// timeout: the timeout ended the run, not the optional task.
			name: "run timeout wins over an incidental optional failure",
			run:  &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_FAILED, Error: "run timed out after 5m0s"},
			taskRuns: []*ajsv1.TaskRun{
				{TaskId: "enrich", Attempt: 1, Status: failed, Error: "search: HTTP error (HTTP 500)", ErrorType: "ToolError"},
				{TaskId: "slow", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_CANCELLED},
			},
			optional:  map[string]bool{"enrich": true},
			wantClass: ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,
			wantTask:  "",
			summary:   "The run failed (timeout): run timed out after 5m0s",
		},
		{
			name: "a required task wins over an optional one",
			run:  &ajsv1.Run{Status: ajsv1.RunStatus_RUN_STATUS_FAILED},
			taskRuns: []*ajsv1.TaskRun{
				{TaskId: "opt", Attempt: 1, Status: failed, Error: "x", ErrorType: "ToolError"},
				{TaskId: "req", Attempt: 1, Status: failed, Error: "y", ErrorType: "Timeout"},
			},
			optional:  map[string]bool{"opt": true},
			wantClass: ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,
			wantTask:  "req",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := Failure(FailureInput{Run: tc.run, TaskRuns: tc.taskRuns, Optional: tc.optional})
			if e.GetClassification() != tc.wantClass {
				t.Fatalf("classification = %v, want %v", e.GetClassification(), tc.wantClass)
			}
			if got := e.GetFailedTask().GetTaskRowId(); got != tc.wantTask {
				t.Fatalf("failed task = %q, want %q", got, tc.wantTask)
			}
			if tc.summary != "" && e.GetSummary() != tc.summary {
				t.Fatalf("summary = %q, want %q", e.GetSummary(), tc.summary)
			}
			// Every failed task row is reported, as the failed task or among
			// the others.
			n := len(e.GetOtherFailedTasks())
			if e.GetFailedTask() != nil {
				n++
			}
			want := 0
			for _, tr := range tc.taskRuns {
				if tr.GetStatus() == failed {
					want++
				}
			}
			if n != want {
				t.Fatalf("reported %d failed tasks, want %d", n, want)
			}
			if tc.wantTask != "" {
				if _, item := SplitRowID(tc.wantTask); (item != nil) != (e.GetFailedTask().ItemIndex != nil) {
					t.Fatalf("item index = %v", e.GetFailedTask().ItemIndex)
				}
				if !slices.Equal(e.GetPath(), []string{e.GetFailedTask().GetTaskId()}) {
					t.Fatalf("path without a spec = %v", e.GetPath())
				}
			}
		})
	}
}

func TestSplitRowID(t *testing.T) {
	tests := []struct {
		row  string
		id   string
		item int32
		has  bool
	}{
		{"fetch", "fetch", 0, false},
		{"fetch[3]", "fetch", 3, true},
		{"odd[x]", "odd[x]", 0, false},
		{"[1]", "[1]", 0, false},
	}
	for _, tc := range tests {
		id, item := SplitRowID(tc.row)
		if id != tc.id || (item != nil) != tc.has || (item != nil && *item != tc.item) {
			t.Errorf("SplitRowID(%q) = %q, %v", tc.row, id, item)
		}
	}
}
