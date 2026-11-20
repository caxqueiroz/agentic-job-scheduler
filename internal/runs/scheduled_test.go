package runs_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// A run a schedule started is recorded running with its workflow's IDs, so
// neither Launch nor the reconciler ever starts it again, even when it is
// later cancelled.
func TestScheduledRunIsNeverLaunched(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFake()
	s := newService(e, f, future)

	const wf = "ajs-sched-2026-11-20T06:00:00Z"
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(wf))
	f.workflows[wf] = runs.WorkflowInfo{TemporalRunID: "t-sched", Running: true}
	for range 2 { // the second insert is an activity retry: nothing changes
		if _, err := e.q.InsertScheduledRun(ctx, db.InsertScheduledRunParams{
			ID: id, NamespaceID: e.ns, JobVersionID: e.version, WorkflowID: wf,
			TemporalRunID: "t-sched", StartedAt: time.Now(),
		}); err != nil {
			t.Fatalf("InsertScheduledRun: %v", err)
		}
	}
	r := e.status(t, id)
	if r.Status != runs.StatusRunning || r.TriggeredBy != runs.TriggerSchedule || r.WorkflowID != wf {
		t.Fatalf("run = %s/%s/%s, want running/schedule/%s", r.Status, r.TriggeredBy, r.WorkflowID, wf)
	}

	if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if _, err := s.ReconcileOnce(ctx); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if err := s.Cancel(ctx, e.ns, id); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if _, err := s.ReconcileOnce(ctx); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if len(f.starts) != 0 {
		t.Fatalf("starts = %v, want none", f.starts)
	}
	for _, c := range f.cancels {
		if c != wf {
			t.Errorf("cancel of %q, want only %q", c, wf)
		}
	}
	if len(f.cancels) == 0 {
		t.Error("the scheduled workflow was not cancelled")
	}
}

// The database refuses a scheduled run that is pending or has no Temporal
// run ID, so the reconciler can never see one.
func TestScheduledRunMustBeStarted(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := uuid.New()
	_, err := e.pool.Exec(ctx, `INSERT INTO runs (id, namespace_id, job_id, job_version_id, workflow_id, triggered_by)
		VALUES ($1, $2, $3, $4, $5, 'schedule')`, id, e.ns, e.job, e.version, "wf-"+id.String())
	if err == nil {
		t.Fatal("pending scheduled run inserted")
	}
	_, err = e.pool.Exec(ctx, `INSERT INTO runs (id, namespace_id, job_id, job_version_id, workflow_id, triggered_by, temporal_run_id)
		VALUES ($1, $2, $3, $4, $5, 'schedule', 't')`, id, e.ns, e.job, e.version, "wf-"+id.String())
	if err == nil {
		t.Fatal("pending scheduled run with a Temporal run ID inserted")
	}
}

// Launch starts the workflow ID stored with the run, not one rebuilt from
// the run ID.
func TestLaunchUsesStoredWorkflowID(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFake()
	s := newService(e, f, future)
	id := uuid.New()
	if _, err := e.q.InsertRun(ctx, db.InsertRunParams{
		ID: id, NamespaceID: e.ns, JobID: e.job, JobVersionID: e.version, Inputs: []byte("{}"),
		WorkflowID: "custom-" + id.String(), TriggeredBy: runs.TriggerWebhook,
	}); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(f.starts) != 1 || f.starts[0] != "custom-"+id.String() {
		t.Fatalf("starts = %v, want [custom-%s]", f.starts, id)
	}
}
