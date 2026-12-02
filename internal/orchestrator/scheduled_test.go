package orchestrator

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func TestCreateScheduledRun(t *testing.T) {
	p := newPG(t, spec("nightly", []*ajsv1.TaskSpec{pyTask("a")}))
	var s testsuite.WorkflowTestSuite
	env := s.NewTestActivityEnvironment()
	a := &Activities{Load: p.q, Index: p.q, Scheduled: p.q}
	env.RegisterActivityWithOptions(a.CreateScheduledRun, activity.RegisterOptions{Name: ActivityCreateScheduledRun})

	in := CreateScheduledRunInput{NamespaceID: p.ns.String(), JobVersionID: p.version.String()}
	var first CreateScheduledRunResult
	for i := range 2 { // a retry returns the same run
		v, err := env.ExecuteActivity(ActivityCreateScheduledRun, in)
		if err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
		var got CreateScheduledRunResult
		if err := v.Get(&got); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = got
		} else if got != first {
			t.Fatalf("retry gave run %s, want %s", got.RunID, first.RunID)
		}
	}
	id := uuid.MustParse(first.RunID)
	r := p.run(t, id)
	if r.Status != runs.StatusRunning || r.TriggeredBy != runs.TriggerSchedule || !r.TemporalRunID.Valid ||
		!r.StartedAt.Valid || string(r.Inputs) != "{}" {
		t.Fatalf("run = %+v", r)
	}
	if want := ScheduledRunID(p.ns, r.WorkflowID); id != want {
		t.Fatalf("run id %s, want %s", id, want)
	}

	// A version of another namespace is never found.
	_, err := env.ExecuteActivity(ActivityCreateScheduledRun, CreateScheduledRunInput{
		NamespaceID: uuid.NewString(), JobVersionID: p.version.String(),
	})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != errTypeNotFound || !appErr.NonRetryable() {
		t.Fatalf("other namespace: err = %v, want non-retryable %s", err, errTypeNotFound)
	}
}

// A stale trigger: the schedule fires after the job was deleted. The run is
// refused before anything is recorded.
func TestCreateScheduledRunForADeletedJob(t *testing.T) {
	p := newPG(t, spec("nightly", []*ajsv1.TaskSpec{pyTask("a")}))
	if _, err := p.q.MarkJobDeleted(context.Background(), db.MarkJobDeletedParams{NamespaceID: p.ns, ID: p.job}); err != nil {
		t.Fatal(err)
	}
	var s testsuite.WorkflowTestSuite
	env := s.NewTestActivityEnvironment()
	a := &Activities{Load: p.q, Index: p.q, Scheduled: p.q}
	env.RegisterActivityWithOptions(a.CreateScheduledRun, activity.RegisterOptions{Name: ActivityCreateScheduledRun})
	_, err := env.ExecuteActivity(ActivityCreateScheduledRun, CreateScheduledRunInput{
		NamespaceID: p.ns.String(), JobVersionID: p.version.String(),
	})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || !appErr.NonRetryable() || appErr.Message() != "the job was deleted" {
		t.Fatalf("err = %v, want non-retryable 'the job was deleted'", err)
	}
	rows, err := p.q.ListRuns(context.Background(), db.ListRunsParams{
		NamespaceID: p.ns, Statuses: []string{}, Triggers: []string{}, RowLimit: 10,
	})
	if err != nil || len(rows) != 0 {
		t.Fatalf("runs recorded for a stale trigger: %v, %v", rows, err)
	}
}

// TestDevServerStaleScheduledTrigger fires a real Temporal Schedule after its
// job was deleted (the schedule's removal had not reached Temporal yet): the
// run is recorded failed with the reason, and no task runs.
func TestDevServerStaleScheduledTrigger(t *testing.T) {
	c := temporalClient(t)
	s := spec("stale-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a", withOutputs("n"))})
	p := newPG(t, s)
	var calls atomic.Int32
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q, Scheduled: p.q}, p.ns.String(),
		map[string]taskFunc{"a": func(context.Context, TaskInput) (map[string]any, error) {
			calls.Add(1)
			return map[string]any{"n": 1}, nil
		}})
	ctx := context.Background()
	p.alertSettings(t, p.ns, []string{"run_failed"}, nil)
	if _, err := p.q.MarkJobDeleted(ctx, db.MarkJobDeletedParams{NamespaceID: p.ns, ID: p.job}); err != nil {
		t.Fatal(err)
	}

	id := "ajs-test-" + uuid.NewString()
	h, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID:   id,
		Spec: client.ScheduleSpec{CronExpressions: []string{"0 0 1 1 *"}},
		Action: &client.ScheduleWorkflowAction{
			ID: id, Workflow: runs.WorkflowName, TaskQueue: queue,
			Args: []any{runs.WorkflowInput{NamespaceID: p.ns.String(), JobVersionID: p.version.String(), Trigger: runs.TriggerSchedule}},
		},
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	t.Cleanup(func() { _ = h.Delete(context.Background()) })
	if err := h.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
		t.Fatalf("trigger: %v", err)
	}

	var run db.ListRunsRow
	deadline := time.Now().Add(30 * time.Second)
	for {
		rows, err := p.q.ListRuns(ctx, db.ListRunsParams{
			NamespaceID: p.ns, Statuses: []string{runs.StatusFailed}, Triggers: []string{runs.TriggerSchedule}, RowLimit: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			run = rows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stale trigger's run was not recorded as failed (%d rows)", len(rows))
		}
		time.Sleep(50 * time.Millisecond)
	}
	r := p.run(t, run.ID)
	if !r.Error.Valid || r.Error.String != "create scheduled run: the job was deleted" {
		t.Fatalf("run error = %+v", r.Error)
	}
	if rows := p.taskRows(t, run.ID); len(rows) != 0 || calls.Load() != 0 {
		t.Fatalf("a task ran for a deleted job: rows %v, calls %d", rows, calls.Load())
	}
	// Like any failed run, the refused run queues its run_failed alert
	// (docs/api.md, DeleteJob).
	if got, want := p.alertRows(t, p.ns), []string{"run_failed:" + run.ID.String() + "/pending"}; !slices.Equal(got, want) {
		t.Fatalf("alerts = %v, want %v", got, want)
	}
}

// TestDevServerScheduledRun starts RunJob from a real Temporal Schedule: the
// workflow records its own run (trigger schedule) and runs the graph.
// Records testdata/histories/scheduled.json with -record-histories.
func TestDevServerScheduledRun(t *testing.T) {
	c := temporalClient(t)
	s := spec("sched-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a", withOutputs("n"))})
	p := newPG(t, s)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q, Scheduled: p.q}, p.ns.String(),
		map[string]taskFunc{"a": succeed(map[string]any{"n": 1})})

	ctx := context.Background()
	id := "ajs-test-" + uuid.NewString()
	h, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID:   id,
		Spec: client.ScheduleSpec{CronExpressions: []string{"0 0 1 1 *"}},
		Action: &client.ScheduleWorkflowAction{
			ID: id, Workflow: runs.WorkflowName, TaskQueue: queue,
			Args: []any{runs.WorkflowInput{NamespaceID: p.ns.String(), JobVersionID: p.version.String(), Trigger: runs.TriggerSchedule}},
		},
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	t.Cleanup(func() { _ = h.Delete(context.Background()) })
	if err := h.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
		t.Fatalf("trigger: %v", err)
	}

	var run db.ListRunsRow
	deadline := time.Now().Add(30 * time.Second)
	for {
		rows, err := p.q.ListRuns(ctx, db.ListRunsParams{
			NamespaceID: p.ns, Statuses: []string{}, Triggers: []string{runs.TriggerSchedule}, RowLimit: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			run = rows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduled run not recorded (%d rows)", len(rows))
		}
		time.Sleep(50 * time.Millisecond)
	}
	wr := c.GetWorkflow(ctx, run.WorkflowID, "")
	var res RunResult
	if err := wr.Get(ctx, &res); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	r := p.run(t, run.ID)
	if r.Status != runs.StatusSucceeded || r.TemporalRunID.String != wr.GetRunID() {
		t.Fatalf("run %s / temporal run %s, want succeeded / %s", r.Status, r.TemporalRunID.String, wr.GetRunID())
	}
	if rows := p.taskRows(t, run.ID); rows["a#1"] != "succeeded" {
		t.Fatalf("task rows %v", rows)
	}
	(&devRun{t: t, c: c}).record("scheduled", wr)
}

// TestDevServerScheduledLateRun checks the reference time against real
// Temporal: a scheduled run is late from the schedule's due time, which
// Temporal records in TemporalScheduledStartTime.
func TestDevServerScheduledLateRun(t *testing.T) {
	c := temporalClient(t)
	s := spec("sched-late-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a")})
	s.LateAfter = durationpb.New(time.Second)
	p := newPG(t, s)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q, Scheduled: p.q}, p.ns.String(),
		map[string]taskFunc{"a": func(context.Context, TaskInput) (map[string]any, error) {
			time.Sleep(3 * time.Second)
			return nil, nil
		}})

	ctx := context.Background()
	id := "ajs-test-" + uuid.NewString()
	h, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID:   id,
		Spec: client.ScheduleSpec{CronExpressions: []string{"0 0 1 1 *"}},
		Action: &client.ScheduleWorkflowAction{
			ID: id, Workflow: runs.WorkflowName, TaskQueue: queue,
			Args: []any{runs.WorkflowInput{NamespaceID: p.ns.String(), JobVersionID: p.version.String(), Trigger: runs.TriggerSchedule}},
		},
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	t.Cleanup(func() { _ = h.Delete(context.Background()) })
	if err := h.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
		t.Fatalf("trigger: %v", err)
	}

	var run db.ListRunsRow
	deadline := time.Now().Add(30 * time.Second)
	for {
		rows, err := p.q.ListRuns(ctx, db.ListRunsParams{
			NamespaceID: p.ns, Statuses: []string{}, Triggers: []string{runs.TriggerSchedule}, RowLimit: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 {
			run = rows[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduled run not recorded (%d rows)", len(rows))
		}
		time.Sleep(50 * time.Millisecond)
	}
	wr := c.GetWorkflow(ctx, run.WorkflowID, "")
	var res RunResult
	if err := wr.Get(ctx, &res); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	desc, err := c.DescribeWorkflow(ctx, run.WorkflowID, wr.GetRunID())
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	scheduled, ok := desc.TypedSearchAttributes.GetTime(scheduledStartKey)
	if !ok {
		t.Fatal("no TemporalScheduledStartTime on the scheduled workflow")
	}
	r := p.run(t, run.ID)
	// Postgres keeps microseconds.
	want := scheduled.Add(time.Second).Truncate(time.Microsecond)
	if r.Status != runs.StatusSucceeded || !r.LateAt.Valid || !r.LateAt.Time.Equal(want) {
		t.Fatalf("run %s late at %v, want succeeded and late at %v", r.Status, r.LateAt, want)
	}
}
