package api_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// classifier builds a failure classifier on the harness's database.
func (h *harness) classifier(cfg api.FailureClassifierConfig) *api.FailureClassifier {
	h.t.Helper()
	c, err := api.NewTestFailureClassifier(api.Deps{
		Pool: h.pool, Logger: slog.New(slog.NewJSONHandler(h.logs, nil)),
	}, cfg)
	if err != nil {
		h.t.Fatalf("classifier: %v", err)
	}
	return c
}

// storedClass is a run's stored failure class and task; ok is false when the
// run has no row.
func (h *harness) storedClass(ns string, runID uuid.UUID) (class ajsv1.FailureClass, task string, ok bool) {
	h.t.Helper()
	var c int16
	err := h.pool.QueryRow(context.Background(),
		`SELECT failure_class, task_id FROM run_failure_classes WHERE namespace_id = $1 AND run_id = $2`,
		h.namespaceUUID(ns), runID).Scan(&c, &task)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false
	}
	if err != nil {
		h.t.Fatalf("read failure class: %v", err)
	}
	return ajsv1.FailureClass(c), task, true
}

// pastNow is a base time an hour ago: runs seeded around it finished long
// enough ago for the classifier to claim them.
func pastNow() time.Time {
	return time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
}

func runOnce(t *testing.T, c *api.FailureClassifier) int {
	t.Helper()
	n, err := c.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	return n
}

func TestClassifierStoresCause(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed: deadline exceeded", now)
	h.seedFailedTask("team-a", run, "fetch", "context deadline exceeded", "Timeout")

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 1 {
		t.Fatalf("classified %d, want 1", n)
	}
	class, task, ok := h.storedClass("team-a", run)
	if !ok || class != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT || task != "fetch" {
		t.Fatalf("stored = %v %q %v, want TIMEOUT fetch", class, task, ok)
	}
}

func TestClassifierSkipsClassified(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)
	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("first pass classified %d, want 1", n)
	}
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("second pass classified %d, want 0", n)
	}
}

func TestClassifierNewestFirst(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	older := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(-time.Hour))
	newer := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)

	c := h.classifier(api.FailureClassifierConfig{Batch: 1})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("first pass classified %d, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", newer); !ok {
		t.Fatal("newer run not classified first")
	}
	if _, _, ok := h.storedClass("team-a", older); ok {
		t.Fatal("older run classified in the first pass of one")
	}
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("second pass classified %d, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", older); !ok {
		t.Fatal("older run not classified in the second pass")
	}
}

// One pass claims failed runs of every namespace and stores each under its
// own namespace.
func TestClassifierClaimsAcrossNamespaces(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	ajob, avs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	a := h.seedFailedRun("team-a", ajob, avs[0], "failed", "boom", now)
	bjob, bvs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"fetch"}, nil))
	b := h.seedFailedRun("team-b", bjob, bvs[0], "failed", "boom", now.Add(-time.Minute))

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 2 {
		t.Fatalf("classified %d, want 2", n)
	}
	if _, _, ok := h.storedClass("team-a", a); !ok {
		t.Error("team-a run not classified")
	}
	if _, _, ok := h.storedClass("team-b", b); !ok {
		t.Error("team-b run not classified")
	}
}

// A run that finished in the last 10 seconds waits, so task rows indexed
// late land before it is classified.
func TestClassifierSkipsFreshRuns(t *testing.T) {
	h := newHarness(t)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", time.Now().UTC().Add(-2*time.Second))
	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("fresh run classified: %d", n)
	}
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE runs SET finished_at = now() - interval '11 seconds' WHERE id = $1`, run); err != nil {
		t.Fatal(err)
	}
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("settled run classified %d, want 1", n)
	}
}

func TestClassifierIgnoresOtherStatuses(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	ok := h.seedFailedRun("team-a", job, vs[0], "succeeded", "", now)
	cancelled := h.seedFailedRun("team-a", job, vs[0], "cancelled", "cancelled by user", now)

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 0 {
		t.Fatalf("classified %d, want 0", n)
	}
	for _, id := range []uuid.UUID{ok, cancelled} {
		if _, _, stored := h.storedClass("team-a", id); stored {
			t.Errorf("run %s has a failure class", id)
		}
	}
}

// A run whose failure input cannot be built is stored as unspecified, so it
// is not tried again on every pass, and only its id is logged.
func TestClassifierStoresBrokenRunUnspecified(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, error, outputs, started_at, finished_at)
		 VALUES ($1, $2, 'fetch', 1, 'failed', 'synthetic-task-error', '"synthetic-stored-output"'::jsonb, now(), now())`,
		h.namespaceUUID("team-a"), run); err != nil {
		t.Fatalf("insert task run: %v", err)
	}

	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("classified %d, want 1", n)
	}
	class, task, ok := h.storedClass("team-a", run)
	if !ok || class != ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED || task != "" {
		t.Fatalf("stored = %v %q %v, want UNSPECIFIED", class, task, ok)
	}
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("broken run classified again: %d", n)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, run.String()) {
		t.Errorf("logs do not name the run: %s", logs)
	}
	for _, frag := range []string{"synthetic-task-error", "synthetic-stored-output", "synthetic-stored"} {
		if strings.Contains(logs, frag) {
			t.Errorf("logs hold stored run data %q: %s", frag, logs)
		}
	}
}

// failingLogs is a log store whose reads fail like a lost connection.
type failingLogs struct{ api.LogStore }

func (failingLogs) ListLastTaskLogs(context.Context, db.ListLastTaskLogsParams) ([]db.TaskLog, error) {
	return nil, errors.New("synthetic-connection-reset")
}

// A database error while gathering a run's failure input stores nothing and
// ends the pass, so the run is tried again on the next one; the log has no
// raw error text.
func TestClassifierTransientErrorRetries(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	older := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(-time.Minute))
	newer := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed", now)
	h.seedFailedTask("team-a", newer, "fetch", "context deadline exceeded", "Timeout")

	broken, err := api.NewTestFailureClassifier(api.Deps{
		Pool: h.pool, Logger: slog.New(slog.NewJSONHandler(h.logs, nil)), Logs: failingLogs{},
	}, api.FailureClassifierConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := broken.RunOnce(context.Background()); err == nil || n != 0 {
		t.Fatalf("RunOnce = %d, %v; want 0 and an error", n, err)
	} else if strings.Contains(err.Error(), "synthetic-connection-reset") {
		t.Errorf("pass error holds the raw error: %v", err)
	}
	for _, id := range []uuid.UUID{newer, older} {
		if _, _, ok := h.storedClass("team-a", id); ok {
			t.Errorf("run %s stored after a database error", id)
		}
	}
	if logs := h.logs.String(); strings.Contains(logs, "synthetic-connection-reset") {
		t.Errorf("logs hold the raw error: %s", logs)
	}

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 2 {
		t.Fatalf("retry classified %d, want 2", n)
	}
	if class, _, _ := h.storedClass("team-a", newer); class != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT {
		t.Fatalf("retried run class = %v, want TIMEOUT", class)
	}
}

func TestClassifierRunStopsWithContext(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.classifier(api.FailureClassifierConfig{Interval: 10 * time.Millisecond}).Run(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, _, ok := h.storedClass("team-a", run); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not classify the run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
}

func TestListRunsFailureClassFilter(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch", "store"}, nil))
	timeout := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed", now.Add(-time.Hour))
	h.seedFailedTask("team-a", timeout, "fetch", "context deadline exceeded", "Timeout")
	tool := h.seedFailedRun("team-a", job, vs[0], "failed", "task store failed", now)
	h.seedFailedTask("team-a", tool, "store", "tool call failed: bad arguments", "ToolError")
	// The same cause in another namespace is never returned.
	ojob, ovs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"fetch"}, nil))
	other := h.seedFailedRun("team-b", ojob, ovs[0], "failed", "task fetch failed", now)
	h.seedFailedTask("team-b", other, "fetch", "context deadline exceeded", "Timeout")
	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 3 {
		t.Fatalf("classified %d, want 3", n)
	}

	list := func(req *ajsv1.ListRunsRequest) ([]string, error) {
		resp, err := c.runs.ListRuns(context.Background(), connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, r := range resp.Msg.GetRuns() {
			ids = append(ids, r.GetId())
		}
		return ids, nil
	}
	tests := []struct {
		name    string
		classes []ajsv1.FailureClass
		want    []string
	}{
		{"timeout", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT}, []string{timeout.String()}},
		{"tool error", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR}, []string{tool.String()}},
		{"either", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT, ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR},
			[]string{tool.String(), timeout.String()}},
		{"none stored", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL}, nil},
		{"no filter", nil, []string{tool.String(), timeout.String()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := list(&ajsv1.ListRunsRequest{FailureClasses: tt.classes})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("runs = %v, want %v", got, tt.want)
			}
		})
	}
	// Waiting runs are never failed: the filter still applies.
	got, err := list(&ajsv1.ListRunsRequest{
		FailureClasses: []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT}, WaitingForApproval: true,
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("waiting with a class = %v, %v; want none", got, err)
	}
	if _, err := list(&ajsv1.ListRunsRequest{FailureClasses: []ajsv1.FailureClass{99}}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown class: %v, want invalid_argument", err)
	}
}
