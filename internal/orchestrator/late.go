package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// ActivityRunLate flags a run that went past its job's late_after.
const ActivityRunLate = "ajs.IndexRunLate"

// lateAfterChange is the GetVersion change id of late runs. A run that
// started without them replays on DefaultVersion and is never flagged. That
// is defensive: an orchestrator without late runs fails a late_after job at
// load, because the strict spec decode rejects the unknown field.
const lateAfterChange = "ajs.late-after"

// scheduledStartKey is the search attribute Temporal sets on a workflow a
// Schedule started: the time the schedule was due, not when it ran.
var scheduledStartKey = temporal.NewSearchAttributeKeyTime("TemporalScheduledStartTime")

// RunLate is the index write that flags a run late. LateAt is the run's
// due time, not the moment the write ran.
type RunLate struct {
	NamespaceID string    `json:"namespace_id"`
	RunID       string    `json:"run_id"`
	LateAt      time.Time `json:"late_at"`
}

// IndexRunLate sets the run's late_at and counts it. A run already late or
// already over is left alone and not counted.
func (a *Activities) IndexRunLate(ctx context.Context, u RunLate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return err
	}
	trigger, err := a.Index.OrchestratorMarkRunLate(ctx, db.OrchestratorMarkRunLateParams{
		NamespaceID: nsID, ID: runID, LateAt: u.LateAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("index run late: %w", err)
	}
	a.Metrics.runLate(ctx, trigger)
	return nil
}

// setupLate arms the late check of a job with late_after, right after the
// run is marked started. The reference is the schedule's due time for a
// scheduled run (the workflow start when the attribute is missing) and the
// workflow start for every other run, retries included. A job without
// late_after adds nothing to the history.
func (r *runner) setupLate(ctx workflow.Context, spec *ajsv1.JobSpec, start time.Time) {
	lateAfter := spec.GetLateAfter()
	if lateAfter == nil {
		return
	}
	if workflow.GetVersion(ctx, lateAfterChange, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	reference := start
	if r.in.Trigger == runs.TriggerSchedule {
		if at, ok := workflow.GetTypedSearchAttributes(ctx).GetTime(scheduledStartKey); ok && !at.IsZero() {
			reference = at
		}
	}
	r.lateDue = reference.Add(lateAfter.AsDuration())
	now := workflow.Now(ctx)
	if r.lateDue.After(now) {
		r.lateTimer = workflow.NewTimer(r.graphCtx, r.lateDue.Sub(now))
		return
	}
	r.markLate()
}

// addLateCase adds the late timer to the run loop's selector. A cancelled
// timer (the run was cancelled) flags nothing.
func (r *runner) addLateCase(sel workflow.Selector) {
	if r.lateTimer == nil {
		return
	}
	sel.AddFuture(r.lateTimer, func(f workflow.Future) {
		r.lateTimer = nil
		if f.Get(r.bg, nil) == nil {
			r.markLate()
		}
	})
}

// checkLate flags a run whose clock reached its due time before the timer
// was handled: the timer and the run's end landed in the same workflow
// task, or shutdown cancelled the timer and drained past the due time.
func (r *runner) checkLate() {
	if r.lateDue.IsZero() || r.markedLate || workflow.Now(r.bg).Before(r.lateDue) {
		return
	}
	r.markLate()
}

// markLate writes the late flag once. A write that fails after its
// retries is logged, like every index write, and not tried again.
func (r *runner) markLate() {
	if r.markedLate {
		return
	}
	r.local(r.bg, ActivityRunLate, RunLate{NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, LateAt: r.lateDue})
	r.markedLate = true
}
