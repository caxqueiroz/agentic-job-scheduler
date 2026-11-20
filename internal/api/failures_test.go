package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// pipelineSpec is fetch -> summarize -> store, with an input schema
// requiring "topic".
func pipelineSpec(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"spec_format": 1,
		"name":        "digest",
		"tasks": []any{
			map[string]any{"id": "fetch", "outputs": []any{map[string]any{"name": "text"}}},
			map[string]any{"id": "summarize", "inputs": map[string]any{
				"text": map[string]any{"task_output": map[string]any{"task": "fetch", "output": "text"}},
			}},
			map[string]any{"id": "store"},
		},
		"edges": []any{
			map[string]any{"from": "fetch", "to": "summarize"},
			map[string]any{"from": "summarize", "to": "store"},
		},
		"input_schema": map[string]any{
			"type": "object", "properties": map[string]any{"topic": map[string]any{"type": "string"}},
			"required": []any{"topic"},
		},
	}
}

func (h *harness) deployPipeline(c clients, job string) {
	h.t.Helper()
	if _, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: mustStruct(h.t, pipelineSpec(h.t)), CodeRef: "registry.example/jobs:1",
	})); err != nil {
		h.t.Fatalf("deploy %s: %v", job, err)
	}
}

type attemptRow struct {
	task      string
	item      int // -1: not a fan-out item
	attempt   int
	status    string
	err       string
	errorType string
	inputs    string
}

// index writes task attempts and the run's final status as the
// orchestrator would.
func (h *harness) index(runID, status, runErr string, rows ...attemptRow) {
	h.t.Helper()
	ctx := context.Background()
	for _, r := range rows {
		row := r.task
		if r.item >= 0 {
			row = fmt.Sprintf("%s[%d]", r.task, r.item)
		}
		if _, err := h.pool.Exec(ctx, `INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, error, error_type, inputs)
			SELECT namespace_id, id, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), NULLIF($7, '')::jsonb FROM runs WHERE id = $1`,
			runID, row, r.attempt, r.status, r.err, r.errorType, r.inputs); err != nil {
			h.t.Fatal(err)
		}
	}
	if _, err := h.pool.Exec(ctx, `UPDATE runs SET status = $2, error = NULLIF($3, ''), finished_at = now() WHERE id = $1`,
		runID, status, runErr); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) logLines(runID, task string, attempt, n int, line func(i int) string) {
	h.t.Helper()
	for i := range n {
		if _, err := h.pool.Exec(context.Background(), `INSERT INTO task_logs (namespace_id, run_id, task_id, attempt, seq, logged_at, level, message)
			SELECT namespace_id, id, $2, $3, $4, now(), 'info', $5 FROM runs WHERE id = $1`,
			runID, task, attempt, i, line(i)); err != nil {
			h.t.Fatal(err)
		}
	}
}

// failedPipeline is a run where fetch succeeded and summarize failed twice
// with a rate limit.
func (h *harness) failedPipeline(c clients, job string) *ajsv1.Run {
	h.t.Helper()
	h.deployPipeline(c, job)
	run := h.start(c, job, map[string]any{"topic": "cats", "api_key": "synthetic-run-key"})
	h.index(run.GetId(), "failed", "task summarize failed: quota (HTTP 429) token=synthetic-token",
		attemptRow{task: "fetch", item: -1, attempt: 1, status: "succeeded"},
		attemptRow{task: "summarize", item: -1, attempt: 1, status: "failed", err: "quota (HTTP 429)", errorType: "RateLimited",
			inputs: `{"text": "hello", "password": "[redacted]"}`},
		attemptRow{task: "summarize", item: -1, attempt: 2, status: "failed", err: "quota (HTTP 429) token=synthetic-token", errorType: "RateLimited",
			inputs: `{"text": "hello", "note": "Bearer synthetic-bearer-value"}`},
		attemptRow{task: "store", item: -1, attempt: 1, status: "skipped"},
	)
	h.logLines(run.GetId(), "summarize", 1, 3, func(i int) string { return fmt.Sprintf("first attempt %d", i) })
	h.logLines(run.GetId(), "summarize", 2, 25, func(i int) string {
		if i == 24 {
			return "giving up password=synthetic-password"
		}
		return fmt.Sprintf("line %d", i)
	})
	return run
}

func explainRun(t *testing.T, c clients, runID string, summary bool) *ajsv1.FailureExplanation {
	t.Helper()
	resp, err := c.runs.ExplainFailure(context.Background(), connect.NewRequest(&ajsv1.ExplainFailureRequest{
		RunId: runID, IncludeLlmSummary: summary,
	}))
	if err != nil {
		t.Fatalf("ExplainFailure: %v", err)
	}
	return resp.Msg.GetExplanation()
}

func TestExplainFailure(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	run := h.failedPipeline(c, "digest")

	e := explainRun(t, c, run.GetId(), true)
	ft := e.GetFailedTask()
	if ft.GetTaskId() != "summarize" || ft.GetAttempts() != 2 || ft.GetErrorType() != "RateLimited" {
		t.Fatalf("failed task = %v", ft)
	}
	if e.GetClassification() != ajsv1.FailureClass_FAILURE_CLASS_RATE_LIMIT || len(e.GetSuggestedSteps()) == 0 {
		t.Fatalf("classification = %v, steps %v", e.GetClassification(), e.GetSuggestedSteps())
	}
	if !slices.Equal(e.GetPath(), []string{"fetch", "summarize"}) {
		t.Fatalf("path = %v", e.GetPath())
	}
	if len(ft.GetHistory()) != 2 || ft.GetHistory()[0].GetAttempt() != 1 {
		t.Fatalf("history = %v", ft.GetHistory())
	}
	logs := ft.GetLastLogs()
	if len(logs) != 20 || logs[0].GetMessage() != "line 5" || logs[19].GetSeq() != 24 {
		t.Fatalf("last logs = %d lines, first %v", len(logs), logs[0])
	}
	if got := ft.GetInputs().AsMap(); got["text"] != "hello" || got["note"] != "[redacted]" {
		t.Fatalf("inputs = %v", got)
	}
	if e.GetRunInputs().AsMap()["topic"] != "cats" || e.GetJobName() != "digest" || e.GetJobVersion() != 1 {
		t.Fatalf("run fields = %v", e)
	}
	// Summaries are off by default, even when asked for.
	if e.GetLlmSummaryStatus() != ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_DISABLED || e.GetLlmSummary() != "" {
		t.Fatalf("summary = %v %q", e.GetLlmSummaryStatus(), e.GetLlmSummary())
	}
	text := e.String()
	for _, secret := range []string{"synthetic-run-key", "synthetic-token", "synthetic-bearer-value", "synthetic-password"} {
		if strings.Contains(text, secret) {
			t.Errorf("explanation holds %q", secret)
		}
	}

	// Another namespace cannot see it.
	other := h.clients(h.token("team-b", auth.ScopeRead))
	_, err := other.runs.ExplainFailure(context.Background(), connect.NewRequest(&ajsv1.ExplainFailureRequest{RunId: run.GetId()}))
	wantCode(t, err, connect.CodeNotFound)
	_, err = c.runs.ExplainFailure(context.Background(), connect.NewRequest(&ajsv1.ExplainFailureRequest{RunId: "nope"}))
	wantCode(t, err, connect.CodeInvalidArgument)

	// A run that has not failed is explained as such, not refused.
	h.deploy(c, "plain")
	running := h.start(c, "plain", map[string]any{"topic": "x"})
	if e := explainRun(t, c, running.GetId(), false); e.GetFailedTask() != nil ||
		!strings.HasPrefix(e.GetSummary(), "The run has not failed") {
		t.Fatalf("running run = %v", e)
	}
}

// fakeSummarizer records summary requests.
type fakeSummarizer struct {
	mu    sync.Mutex
	calls []runs.SummarizeInput
	ids   []string
	res   runs.SummarizeResult
	err   error
}

func (f *fakeSummarizer) SummarizeFailure(_ context.Context, workflowID string, in runs.SummarizeInput) (runs.SummarizeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	f.ids = append(f.ids, workflowID)
	return f.res, f.err
}

func TestExplainFailureLLMSummary(t *testing.T) {
	f := &fakeSummarizer{res: runs.SummarizeResult{Text: "Rate limited; retry later. key sk-abcdefghijklmnopqrstuv", Provider: "stub", Model: "stub"}}
	h := newHarness(t, func(d *api.Deps) {
		d.Summaries = api.SummaryConfig{Enabled: true, TaskQueue: "explain-q", Summarizer: f}
	})
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	run := h.failedPipeline(c, "digest")

	if e := explainRun(t, c, run.GetId(), false); e.GetLlmSummaryStatus() != ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_DISABLED || len(f.calls) != 0 {
		t.Fatalf("not asked for: status %v, %d calls", e.GetLlmSummaryStatus(), len(f.calls))
	}
	e := explainRun(t, c, run.GetId(), true)
	if e.GetLlmSummaryStatus() != ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_OK ||
		e.GetLlmSummary() != "Rate limited; retry later. key [redacted]" {
		t.Fatalf("summary = %v %q", e.GetLlmSummaryStatus(), e.GetLlmSummary())
	}
	if len(f.calls) != 1 || f.calls[0].TaskQueue != "explain-q" || !strings.HasPrefix(f.ids[0], "explain-summary:") {
		t.Fatalf("calls = %+v ids %v", f.calls, f.ids)
	}
	// The model sees the redacted explanation only.
	var sent map[string]any
	if err := json.Unmarshal([]byte(f.calls[0].Explanation), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["job_name"] != "digest" || strings.Contains(f.calls[0].Explanation, "synthetic-token") ||
		strings.Contains(f.calls[0].Explanation, "synthetic-run-key") {
		t.Fatalf("sent = %s", f.calls[0].Explanation)
	}
	// The second time it comes from the cache.
	if again := explainRun(t, c, run.GetId(), true); again.GetLlmSummary() != e.GetLlmSummary() || len(f.calls) != 1 {
		t.Fatalf("cached: %q, %d calls", again.GetLlmSummary(), len(f.calls))
	}
}

func TestExplainFailureLLMSummaryUnavailable(t *testing.T) {
	for name, f := range map[string]*fakeSummarizer{
		"error":   {err: errors.New("explainer down")},
		"refusal": {res: runs.SummarizeResult{Refused: true}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(d *api.Deps) { d.Summaries = api.SummaryConfig{Enabled: true, Summarizer: f} })
			c := h.clients(h.token("team-a", auth.ScopeAdmin))
			run := h.failedPipeline(c, "digest")
			e := explainRun(t, c, run.GetId(), true)
			if e.GetLlmSummaryStatus() != ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_UNAVAILABLE || e.GetFailedTask() == nil {
				t.Fatalf("explanation = %v", e)
			}
			if strings.Contains(h.logs.String(), "synthetic-token") {
				t.Fatal("a secret reached the log")
			}
		})
	}
}

func snapshot(tasks map[string]runs.SnapshotTask) runs.ReuseSnapshot {
	return runs.ReuseSnapshot{Tasks: tasks}
}

var pipelineSnapshot = snapshot(map[string]runs.SnapshotTask{
	"fetch":     {State: "succeeded", Outputs: map[string]any{"text": "from temporal"}},
	"summarize": {State: "failed"},
	"store":     {State: "skipped"},
})

func (h *harness) reuseOf(runID string) runs.Reuse {
	h.t.Helper()
	var data []byte
	if err := h.pool.QueryRow(context.Background(), `SELECT reuse FROM runs WHERE id = $1`, runID).Scan(&data); err != nil {
		h.t.Fatal(err)
	}
	var r runs.Reuse
	if data != nil {
		if err := json.Unmarshal(data, &r); err != nil {
			h.t.Fatal(err)
		}
	}
	return r
}

func retry(c clients, runID, from string) (*ajsv1.Run, error) {
	resp, err := c.runs.RetryRun(context.Background(), connect.NewRequest(&ajsv1.RetryRunRequest{
		RunId: runID, FromTaskId: from, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_MANUAL,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRun(), nil
}

func TestRetryRun(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	src := h.failedPipeline(c, "digest")

	got, err := retry(c, src.GetId(), "")
	if err != nil {
		t.Fatalf("RetryRun: %v", err)
	}
	if got.GetRetryOfRunId() != src.GetId() || got.GetRetryFromTaskId() != "" || got.GetId() == src.GetId() ||
		got.GetInputs().AsMap()["topic"] != "cats" || got.GetJobVersion() != src.GetJobVersion() ||
		got.GetTrigger() != ajsv1.RunTrigger_RUN_TRIGGER_MANUAL || got.GetStatus() != ajsv1.RunStatus_RUN_STATUS_RUNNING {
		t.Fatalf("retry = %v", got)
	}
	if r := h.reuseOf(got.GetId()); r.Tasks != nil {
		t.Fatalf("a plain retry reuses %v", r)
	}
	if !h.launcher.workflows[runs.WorkflowID(uuid.MustParse(got.GetId()))] {
		t.Fatal("the retry's workflow was not started")
	}
}

func TestRetryFromTask(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	src := h.failedPipeline(c, "digest")
	h.launcher.setSnapshot(src.GetWorkflowId(), pipelineSnapshot)

	// The index is stale: it says fetch failed and lost its outputs. The
	// reuse set comes from Temporal's snapshot, so this changes nothing.
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE task_runs SET status = 'failed', outputs = NULL WHERE run_id = $1 AND task_id = 'fetch'`, src.GetId()); err != nil {
		t.Fatal(err)
	}
	got, err := retry(c, src.GetId(), "summarize")
	if err != nil {
		t.Fatalf("RetryRun: %v", err)
	}
	if got.GetRetryOfRunId() != src.GetId() || got.GetRetryFromTaskId() != "summarize" {
		t.Fatalf("retry = %v", got)
	}
	r := h.reuseOf(got.GetId())
	if r.FromRunID != src.GetId() || r.FromTaskID != "summarize" || len(r.Tasks) != 1 ||
		r.Tasks["fetch"].Outputs["text"] != "from temporal" {
		t.Fatalf("reuse = %+v", r)
	}

	// With the index rows gone entirely, the same.
	if _, err := h.pool.Exec(context.Background(), `DELETE FROM task_runs WHERE run_id = $1`, src.GetId()); err != nil {
		t.Fatal(err)
	}
	again, err := retry(c, src.GetId(), "summarize")
	if err != nil {
		t.Fatalf("RetryRun without index rows: %v", err)
	}
	if r := h.reuseOf(again.GetId()); r.Tasks["fetch"].Outputs["text"] != "from temporal" {
		t.Fatalf("reuse = %+v", r)
	}
}

func TestRetryFromTaskRefusals(t *testing.T) {
	tests := []struct {
		name  string
		from  string
		setup func(h *harness, src *ajsv1.Run)
		code  connect.Code
		msg   string
	}{
		{
			name: "history unavailable", from: "summarize",
			setup: func(*harness, *ajsv1.Run) {}, // no snapshot
			code:  connect.CodeFailedPrecondition, msg: "history is no longer available",
		},
		{
			name: "temporal unreachable", from: "summarize",
			setup: func(h *harness, _ *ajsv1.Run) { h.launcher.snapErr = errors.New("connection refused") },
			code:  connect.CodeUnavailable,
		},
		{
			name: "upstream did not succeed", from: "summarize",
			setup: func(h *harness, src *ajsv1.Run) {
				h.launcher.setSnapshot(src.GetWorkflowId(), snapshot(map[string]runs.SnapshotTask{
					"fetch": {State: "failed"}, "summarize": {State: "skipped"}, "store": {State: "skipped"},
				}))
			},
			code: connect.CodeFailedPrecondition, msg: "retry from fetch instead",
		},
		{
			name: "snapshot does not match the spec", from: "summarize",
			setup: func(h *harness, src *ajsv1.Run) {
				h.launcher.setSnapshot(src.GetWorkflowId(), snapshot(map[string]runs.SnapshotTask{
					"fetch": {State: "succeeded", Outputs: map[string]any{}},
				}))
			},
			code: connect.CodeFailedPrecondition, msg: "do not match its job spec",
		},
		{
			name: "run still running in Temporal", from: "summarize",
			setup: func(h *harness, src *ajsv1.Run) {
				h.launcher.setSnapshot(src.GetWorkflowId(), snapshot(map[string]runs.SnapshotTask{
					"fetch": {State: "succeeded"}, "summarize": {State: "running"}, "store": {State: "pending"},
				}))
			},
			code: connect.CodeFailedPrecondition, msg: "has not finished",
		},
		{
			name: "outputs too large", from: "summarize",
			setup: func(h *harness, src *ajsv1.Run) {
				h.launcher.setSnapshot(src.GetWorkflowId(), snapshot(map[string]runs.SnapshotTask{
					"fetch":     {State: "succeeded", Outputs: map[string]any{"text": strings.Repeat("x", 1<<20)}},
					"summarize": {State: "failed"}, "store": {State: "skipped"},
				}))
			},
			code: connect.CodeFailedPrecondition, msg: "too large",
		},
		{
			name: "unknown task", from: "nope",
			setup: func(h *harness, src *ajsv1.Run) { h.launcher.setSnapshot(src.GetWorkflowId(), pipelineSnapshot) },
			code:  connect.CodeInvalidArgument,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			c := h.clients(h.token("team-a", auth.ScopeAdmin))
			src := h.failedPipeline(c, "digest")
			tc.setup(h, src)
			before := h.runCount()
			_, err := retry(c, src.GetId(), tc.from)
			wantCode(t, err, tc.code)
			if tc.msg != "" && !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want %q", err, tc.msg)
			}
			if n := h.runCount(); n != before {
				t.Fatalf("a run was created: %d -> %d", before, n)
			}
		})
	}
}

func TestRetryRunScope(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	src := h.failedPipeline(c, "digest")

	_, err := retry(h.clients(h.token("team-a", auth.ScopeRead)), src.GetId(), "")
	wantCode(t, err, connect.CodePermissionDenied)
	_, err = retry(h.clients(h.token("team-b", auth.ScopeRun)), src.GetId(), "")
	wantCode(t, err, connect.CodeNotFound)

	h.deploy(c, "plain")
	running := h.start(c, "plain", map[string]any{"topic": "x"})
	_, err = retry(c, running.GetId(), "")
	wantCode(t, err, connect.CodeFailedPrecondition)
}
