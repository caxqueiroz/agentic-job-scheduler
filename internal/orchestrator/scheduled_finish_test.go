package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// pausingStore records scheduled runs in Postgres, but stops right after the
// insert: it reports the insert on inserted, waits for release, then returns
// result (nil for success).
type pausingStore struct {
	*db.Queries
	inserted chan struct{}
	release  chan struct{}
	result   error
}

func (s *pausingStore) InsertScheduledRun(ctx context.Context, arg db.InsertScheduledRunParams) (int64, error) {
	n, err := s.Queries.InsertScheduledRun(ctx, arg)
	if err != nil {
		return n, err
	}
	select {
	case s.inserted <- struct{}{}:
	default:
	}
	<-s.release
	return n, s.result
}

// startScheduled starts RunJob the way a Temporal Schedule does: no run ID.
func startScheduled(t *testing.T, c client.Client, queue string, p *pg) client.WorkflowRun {
	t.Helper()
	wr, err := c.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: "ajs-test-" + uuid.NewString() + "-2026-11-20T06:00:00Z", TaskQueue: queue,
	}, runs.WorkflowName, runs.WorkflowInput{
		NamespaceID: p.ns.String(), JobVersionID: p.version.String(), Trigger: runs.TriggerSchedule,
	})
	if err != nil {
		t.Fatalf("start workflow: %v", err)
	}
	return wr
}

// A cancel that arrives after CreateScheduledRun inserted the row but before
// it returned must still end the run: the API's cancel moved it to
// cancelling, and the reconciler leaves closed workflows to the orchestrator.
func TestDevServerScheduledRunCancelledDuringCreate(t *testing.T) {
	c := temporalClient(t)
	s := spec("sched-cancel-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a")})
	p := newPG(t, s)
	store := &pausingStore{Queries: p.q, inserted: make(chan struct{}, 1), release: make(chan struct{})}
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q, Scheduled: store}, p.ns.String(), nil)
	ctx := context.Background()

	wr := startScheduled(t, c, queue, p)
	select {
	case <-store.inserted:
	case <-time.After(30 * time.Second):
		t.Fatal("the scheduled run was never inserted")
	}
	runID := ScheduledRunID(p.ns, wr.GetID())
	// What CancelRun does: mark the run cancelling, cancel the workflow.
	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	if err := svc.Cancel(ctx, p.ns, runID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	time.Sleep(300 * time.Millisecond) // let the cancel reach the workflow first
	close(store.release)

	gctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var res RunResult
	wantCanceled(t, wr.Get(gctx, &res))
	r := p.run(t, runID)
	if r.Status != runs.StatusCancelled || !r.FinishedAt.Valid {
		t.Fatalf("run = %s, finished %v; want cancelled and finished", r.Status, r.FinishedAt.Valid)
	}
	(&devRun{t: t, c: c}).record("scheduled_cancel_during_create", wr)
}

// When CreateScheduledRun inserted the row but its result never came back,
// the run is still ended, under the ID derived from the workflow ID.
func TestDevServerScheduledRunLostCreateResult(t *testing.T) {
	c := temporalClient(t)
	s := spec("sched-lost-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a")})
	p := newPG(t, s)
	store := &pausingStore{
		Queries: p.q, inserted: make(chan struct{}, 1), release: make(chan struct{}),
		result: temporal.NewNonRetryableApplicationError("connection reset", "Transient", nil),
	}
	close(store.release)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q, Scheduled: store}, p.ns.String(), nil)

	wr := startScheduled(t, c, queue, p)
	gctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var res RunResult
	if err := wr.Get(gctx, &res); err == nil || !strings.Contains(err.Error(), "create scheduled run") {
		t.Fatalf("workflow error = %v; want the create failure", err)
	}
	r := p.run(t, ScheduledRunID(p.ns, wr.GetID()))
	if r.Status != runs.StatusFailed || !r.FinishedAt.Valid || r.TriggeredBy != runs.TriggerSchedule {
		t.Fatalf("run = %+v; want failed, finished, trigger schedule", r)
	}
	(&devRun{t: t, c: c}).record("scheduled_create_failed", wr)
}

func TestFinishScheduledRun(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("nightly", []*ajsv1.TaskSpec{pyTask("a")}))
	now := time.Now()
	// finish returns 1 when the write ended the run (a row came back with
	// its trigger), 0 when it changed nothing.
	finish := func(id uuid.UUID, wf, status string) int64 {
		t.Helper()
		row, err := p.q.FinishScheduledRun(ctx, db.FinishScheduledRunParams{
			ID: id, NamespaceID: p.ns, JobVersionID: p.version, WorkflowID: wf, TemporalRunID: "t",
			Status: status, Error: text("boom"), FinishedAt: now,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return 0
		}
		if err != nil {
			t.Fatalf("finish: %v", err)
		}
		if row.TriggeredBy != "schedule" || !row.FinishedAt.Valid || !row.StartedAt.Valid {
			t.Fatalf("finish row = %+v", row)
		}
		return 1
	}
	insert := func(id uuid.UUID, wf string) {
		t.Helper()
		if _, err := p.q.InsertScheduledRun(ctx, db.InsertScheduledRunParams{
			ID: id, NamespaceID: p.ns, JobVersionID: p.version, WorkflowID: wf, TemporalRunID: "t", StartedAt: now,
		}); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	// No row yet: the run is recorded already failed, and an insert that
	// lands later (a stale attempt) leaves it failed.
	wf := "ajs-x-1"
	id := ScheduledRunID(p.ns, wf)
	if n := finish(id, wf, runs.StatusFailed); n != 1 {
		t.Fatalf("finish of a missing run wrote %d rows", n)
	}
	insert(id, wf)
	if r := p.run(t, id); r.Status != runs.StatusFailed || r.Error.String != "boom" {
		t.Fatalf("after a late insert: %s %q", r.Status, r.Error.String)
	}

	// A running row is ended.
	wf = "ajs-x-2"
	id = ScheduledRunID(p.ns, wf)
	insert(id, wf)
	if n := finish(id, wf, runs.StatusCancelled); n != 1 || p.run(t, id).Status != runs.StatusCancelled {
		t.Fatalf("finish of a running run: %d rows, status %s", n, p.run(t, id).Status)
	}

	// A terminal row keeps its status; another workflow's row is not touched.
	if n := finish(id, wf, runs.StatusFailed); n != 0 || p.run(t, id).Status != runs.StatusCancelled {
		t.Fatal("finish changed a terminal run")
	}
	if n := finish(id, "another-workflow", runs.StatusFailed); n != 0 {
		t.Fatal("finish changed the run of another workflow")
	}
	// Only failed and cancelled are written.
	if n := finish(ScheduledRunID(p.ns, "ajs-x-3"), "ajs-x-3", runs.StatusSucceeded); n != 0 {
		t.Fatal("finish wrote a succeeded run")
	}
	// A version of another namespace writes nothing.
	if _, err := p.q.FinishScheduledRun(ctx, db.FinishScheduledRunParams{
		ID: uuid.New(), NamespaceID: uuid.New(), JobVersionID: p.version, WorkflowID: "w", TemporalRunID: "t",
		Status: runs.StatusFailed, FinishedAt: now,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("other namespace: %v, want no row", err)
	}
}

func TestFinishScheduledRunFailedQueuesAlert(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("nightly", []*ajsv1.TaskSpec{pyTask("a")}))
	p.alertSettings(t, p.ns, []string{"run_failed"}, nil)
	finish := func(wf, status string) uuid.UUID {
		t.Helper()
		id := ScheduledRunID(p.ns, wf)
		if _, err := p.q.FinishScheduledRun(ctx, db.FinishScheduledRunParams{
			ID: id, NamespaceID: p.ns, JobVersionID: p.version, WorkflowID: wf, TemporalRunID: "t",
			Status: status, Error: text("boom"), FinishedAt: time.Now(),
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) { // no row: the run was already over
			t.Fatalf("finish: %v", err)
		}
		return id
	}

	failed := finish("ajs-alert-1", runs.StatusFailed)
	finish("ajs-alert-2", runs.StatusCancelled)
	wantAlerts(t, p.alertRows(t, p.ns), "run_failed:"+failed.String()+"/pending")

	// Ending a run that was already inserted queues the alert too, once.
	wf := "ajs-alert-3"
	id := ScheduledRunID(p.ns, wf)
	if _, err := p.q.InsertScheduledRun(ctx, db.InsertScheduledRunParams{
		ID: id, NamespaceID: p.ns, JobVersionID: p.version, WorkflowID: wf, TemporalRunID: "t", StartedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	finish(wf, runs.StatusFailed)
	finish(wf, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns), "run_failed:"+failed.String()+"/pending", "run_failed:"+id.String()+"/pending")
}
