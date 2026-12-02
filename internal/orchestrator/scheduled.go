package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Activities of runs started by a Temporal Schedule.
const (
	// ActivityCreateScheduledRun records the run of a workflow a Temporal
	// Schedule started.
	ActivityCreateScheduledRun = "ajs.CreateScheduledRun"
	// ActivityScheduledRunFinished ends a scheduled run that could not be
	// recorded as started (local activity).
	ActivityScheduledRunFinished = "ajs.IndexScheduledRunFinished"
)

// ScheduledRunStore records scheduled runs. *db.Queries implements it.
type ScheduledRunStore interface {
	ScheduledVersionJobDeleted(ctx context.Context, arg db.ScheduledVersionJobDeletedParams) (bool, error)
	InsertScheduledRun(ctx context.Context, arg db.InsertScheduledRunParams) (int64, error)
	GetRun(ctx context.Context, arg db.GetRunParams) (db.GetRunRow, error)
	FinishScheduledRun(ctx context.Context, arg db.FinishScheduledRunParams) (db.FinishScheduledRunRow, error)
}

// ScheduledRunFinish ends a scheduled run whose CreateScheduledRun failed.
type ScheduledRunFinish struct {
	NamespaceID   string    `json:"namespace_id"`
	JobVersionID  string    `json:"job_version_id"`
	RunID         string    `json:"run_id"`
	WorkflowID    string    `json:"workflow_id"`
	TemporalRunID string    `json:"temporal_run_id"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	At            time.Time `json:"at"`
}

// CreateScheduledRunInput identifies the scheduled job version.
type CreateScheduledRunInput struct {
	NamespaceID  string `json:"namespace_id"`
	JobVersionID string `json:"job_version_id"`
}

// CreateScheduledRunResult is the run recorded for the workflow.
type CreateScheduledRunResult struct {
	RunID string `json:"run_id"`
}

// ScheduledRunID is the run ID of a scheduled workflow: the same on every
// attempt, distinct per workflow.
func ScheduledRunID(nsID uuid.UUID, workflowID string) uuid.UUID {
	return uuid.NewSHA1(nsID, []byte(workflowID))
}

// CreateScheduledRun records the calling workflow's run, already running
// with the workflow's own IDs and empty inputs, so the API's reconciler never
// starts it. A retry finds the row it inserted before.
func (a *Activities) CreateScheduledRun(ctx context.Context, in CreateScheduledRunInput) (CreateScheduledRunResult, error) {
	if a.Scheduled == nil {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError(
			"scheduled runs are not configured", errTypeInvalidRun, nil)
	}
	nsID, err := uuid.Parse(in.NamespaceID)
	if err != nil {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError("namespace id: "+err.Error(), errTypeInvalidRun, nil)
	}
	versionID, err := uuid.Parse(in.JobVersionID)
	if err != nil {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError("job version id: "+err.Error(), errTypeInvalidRun, nil)
	}
	// A stale trigger: the schedule fired after its job was deleted, before
	// the schedule's removal reached Temporal. The run is refused; the
	// workflow records it as failed with this reason and runs no task.
	deleted, err := a.Scheduled.ScheduledVersionJobDeleted(ctx, db.ScheduledVersionJobDeletedParams{
		NamespaceID: nsID, JobVersionID: versionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError("job version not found", errTypeNotFound, nil)
	}
	if err != nil {
		return CreateScheduledRunResult{}, fmt.Errorf("check scheduled job: %w", err)
	}
	if deleted {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError("the job was deleted", errTypeNotFound, nil)
	}
	wf := activity.GetInfo(ctx).WorkflowExecution
	id := ScheduledRunID(nsID, wf.ID)
	if _, err := a.Scheduled.InsertScheduledRun(ctx, db.InsertScheduledRunParams{
		ID: id, NamespaceID: nsID, JobVersionID: versionID, WorkflowID: wf.ID,
		TemporalRunID: wf.RunID, StartedAt: time.Now(),
	}); err != nil {
		return CreateScheduledRunResult{}, fmt.Errorf("insert scheduled run: %w", err)
	}
	run, err := a.Scheduled.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		// Nothing inserted: the version is not in this namespace.
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError("job version not found", errTypeNotFound, nil)
	}
	if err != nil {
		return CreateScheduledRunResult{}, fmt.Errorf("get scheduled run: %w", err)
	}
	if run.WorkflowID != wf.ID || run.JobVersionID != versionID || run.TriggeredBy != runs.TriggerSchedule {
		return CreateScheduledRunResult{}, temporal.NewNonRetryableApplicationError(
			"run id is taken by another run", errTypeInvalidRun, nil)
	}
	return CreateScheduledRunResult{RunID: id.String()}, nil
}

// IndexScheduledRunFinished writes the terminal status of a scheduled run
// whether or not CreateScheduledRun inserted its row, so a row inserted by
// an attempt whose result was lost, or that finished after the workflow gave
// up on it, never stays running.
func (a *Activities) IndexScheduledRunFinished(ctx context.Context, u ScheduledRunFinish) error {
	if a.Scheduled == nil {
		return nil
	}
	nsID, runID, versionID, err := parseIDs(u.NamespaceID, u.RunID, u.JobVersionID)
	if err != nil {
		return err
	}
	row, err := a.Scheduled.FinishScheduledRun(ctx, db.FinishScheduledRunParams{
		ID: runID, NamespaceID: nsID, JobVersionID: versionID, WorkflowID: u.WorkflowID,
		TemporalRunID: u.TemporalRunID, Status: u.Status, Error: text(u.Error), FinishedAt: u.At,
	})
	if err := a.Metrics.runEnded(ctx, u.Status, row.StartedAt, row.FinishedAt, row.TriggeredBy, err); err != nil {
		return fmt.Errorf("index scheduled run finished: %w", err)
	}
	return nil
}
