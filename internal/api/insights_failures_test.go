package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// seedFailedRun inserts a run with the given status and creation time, with
// a run-level error, and returns its ID.
func (h *harness) seedFailedRun(ns string, jobID, versionID uuid.UUID, status, runErr string, created time.Time) uuid.UUID {
	h.t.Helper()
	var id uuid.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, error, workflow_id, created_at, started_at, finished_at)
		 VALUES ($1, $2, $3, $4, NULLIF($5, ''), gen_random_uuid()::text, $6, $6, $6::timestamptz + interval '2 seconds') RETURNING id`,
		h.namespaceUUID(ns), jobID, versionID, status, runErr, created).Scan(&id); err != nil {
		h.t.Fatalf("insert run: %v", err)
	}
	return id
}

func (h *harness) seedFailedTask(ns string, runID uuid.UUID, task, errText, errType string) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, error, error_type, started_at, finished_at)
		 VALUES ($1, $2, $3, 1, 'failed', $4, NULLIF($5, ''), now(), now())`,
		h.namespaceUUID(ns), runID, task, errText, errType); err != nil {
		h.t.Fatalf("insert task run: %v", err)
	}
}

func listJobFailures(c clients, req *ajsv1.ListJobFailuresRequest) (*ajsv1.ListJobFailuresResponse, error) {
	resp, err := c.insights.ListJobFailures(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// seedThreeFailures seeds a timeout, a tool error and a run-level error
// (oldest first) plus a succeeded run, and returns the run IDs oldest first.
func (h *harness) seedThreeFailures(t *testing.T, ns, name string, now time.Time) (uuid.UUID, []uuid.UUID) {
	t.Helper()
	job, vs := h.seedGridJob(ns, name, gridSpec(t, []string{"fetch", "store"}, map[string][]string{"store": {"fetch"}}))
	r1 := h.seedFailedRun(ns, job, vs[0], "failed", "task fetch failed: deadline exceeded", now.Add(-3*time.Hour))
	h.seedFailedTask(ns, r1, "fetch", "context deadline exceeded", "Timeout")
	r2 := h.seedFailedRun(ns, job, vs[0], "failed", "task store failed: tool call failed", now.Add(-2*time.Hour))
	h.seedFailedTask(ns, r2, "store", "tool call failed: bad arguments", "ToolError")
	r3 := h.seedFailedRun(ns, job, vs[0], "failed", "worker crashed password=synthetic-secret", now.Add(-time.Hour))
	h.seedFailedRun(ns, job, vs[0], "succeeded", "", now)
	return job, []uuid.UUID{r1, r2, r3}
}

func TestJobFailures(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	_, ids := h.seedThreeFailures(t, "team-a", "etl", now)

	r, err := listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		run   uuid.UUID
		class ajsv1.FailureClass
		task  string
	}{
		{ids[2], ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION, ""},
		{ids[1], ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR, "store"},
		{ids[0], ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT, "fetch"},
	}
	if len(r.GetFailures()) != len(want) {
		t.Fatalf("failures = %d, want %d", len(r.GetFailures()), len(want))
	}
	for i, w := range want {
		f := r.GetFailures()[i]
		if f.GetRunId() != w.run.String() || f.GetFailureClass() != w.class || f.GetTaskId() != w.task {
			t.Errorf("failure %d = %s %v %q, want %s %v %q", i, f.GetRunId(), f.GetFailureClass(), f.GetTaskId(), w.run, w.class, w.task)
		}
		if f.GetSummary() == "" || strings.ContainsAny(f.GetSummary(), "\r\n") {
			t.Errorf("failure %d summary = %q", i, f.GetSummary())
		}
		if strings.Contains(f.GetSummary(), "synthetic-secret") {
			t.Errorf("failure %d summary leaks a secret: %q", i, f.GetSummary())
		}
		if f.GetFinishedAt() == nil {
			t.Errorf("failure %d has no finished_at", i)
		}
	}
}

func TestJobFailuresLimits(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"a"}, nil))
	for i := 0; i < 8; i++ {
		h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(time.Duration(i)*time.Minute))
	}
	// Another namespace's job of the same name.
	other, ovs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"x"}, nil))
	h.seedFailedRun("team-b", other, ovs[0], "failed", "boom", now)

	for _, n := range []int32{21, -1} {
		if _, err := listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl", Limit: n}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("limit %d: %v", n, err)
		}
	}
	if _, err := listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "nope"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown job: %v", err)
	}
	r, err := listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl"})
	if err != nil || len(r.GetFailures()) != 5 {
		t.Fatalf("default limit: %d failures, %v", len(r.GetFailures()), err)
	}
	r, err = listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl", Limit: 20})
	if err != nil || len(r.GetFailures()) != 8 {
		t.Fatalf("limit 20: %d failures, %v (another namespace leaked?)", len(r.GetFailures()), err)
	}
	r, err = listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl", Limit: 2})
	if err != nil || len(r.GetFailures()) != 2 {
		t.Fatalf("limit 2: %d failures, %v", len(r.GetFailures()), err)
	}
	// team-b's token sees only team-b's run.
	cb := h.clients(h.token("team-b", auth.ScopeRead))
	if r, err = listJobFailures(cb, &ajsv1.ListJobFailuresRequest{JobName: "etl"}); err != nil || len(r.GetFailures()) != 1 {
		t.Fatalf("team-b: %d failures, %v", len(r.GetFailures()), err)
	}
}

func TestJobFailuresNeverSummarize(t *testing.T) {
	f := &fakeSummarizer{res: runs.SummarizeResult{Text: "never asked for", Provider: "stub", Model: "stub"}}
	h := newHarness(t, func(d *api.Deps) {
		d.Summaries = api.SummaryConfig{Enabled: true, TaskQueue: "explain-q", Summarizer: f}
	})
	c := h.clients(h.token("team-a", auth.ScopeRead))
	h.seedThreeFailures(t, "team-a", "etl", time.Now().UTC())

	r, err := listJobFailures(c, &ajsv1.ListJobFailuresRequest{JobName: "etl"})
	if err != nil || len(r.GetFailures()) != 3 {
		t.Fatalf("failures = %d, %v", len(r.GetFailures()), err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("summarizer called %d times, want 0", len(f.calls))
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), "SELECT count(*) FROM run_failure_summaries").Scan(&n); err != nil || n != 0 {
		t.Fatalf("run_failure_summaries rows = %d, %v", n, err)
	}
}
