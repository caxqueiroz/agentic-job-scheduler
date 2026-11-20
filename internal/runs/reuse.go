package runs

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// ReuseQueryName is the RunJob query that returns a run's task states and
// the outputs of its succeeded tasks (orchestrator.QueryReuseSnapshot).
const ReuseQueryName = "ajs.reuse_snapshot"

// ReuseSnapshot is what ReuseQueryName returns: the workflow's own view of
// a run, the source of truth for what a retry from a task may reuse.
type ReuseSnapshot struct {
	// Tasks maps every task id of the run's spec to its state.
	Tasks map[string]SnapshotTask `json:"tasks"`
}

// SnapshotTask is one task in a ReuseSnapshot.
type SnapshotTask struct {
	// State is "pending", "running", "succeeded", "failed", "skipped" or
	// "cancelled".
	State string `json:"state"`
	// Outputs are, for a succeeded task, exactly what downstream tasks
	// read: for a fan-out, the merged outputs of every item's final
	// successful attempt in item order. A fan-out only succeeds when every
	// item did.
	Outputs map[string]any `json:"outputs,omitempty"`
	// FanOut and ItemCount describe a succeeded fan-out task (ItemCount may
	// be 0: a fan-out over an empty list).
	FanOut    bool `json:"fan_out,omitempty"`
	ItemCount int  `json:"item_count,omitempty"`
}

// Reuse is the frozen reuse set of a retry from a task, stored on the new
// run (runs.reuse) and handed to its workflow by LoadRun.
type Reuse struct {
	// FromRunID is the retried run.
	FromRunID string `json:"from_run_id"`
	// FromTaskID is the task the retry starts from; it must end up pending.
	FromTaskID string `json:"from_task_id"`
	// Tasks maps each reused task id to its outputs.
	Tasks map[string]ReusedTask `json:"tasks"`
}

// ReusedTask is one reused task.
type ReusedTask struct {
	Outputs map[string]any `json:"outputs"`
}

// ErrSnapshotUnavailable means Temporal could not answer the reuse
// snapshot query (the history is gone, or the run never loaded its graph).
var ErrSnapshotUnavailable = errors.New("run history is no longer available")

// SnapshotQuerier reads a run's reuse snapshot from Temporal. The Temporal
// launcher implements it.
type SnapshotQuerier interface {
	ReuseSnapshot(ctx context.Context, workflowID, temporalRunID string) (ReuseSnapshot, error)
}

var _ SnapshotQuerier = (*TemporalLauncher)(nil)

// ReuseSnapshot queries a closed or running RunJob workflow. A missing
// workflow or a failed query wraps ErrSnapshotUnavailable; other errors
// (Temporal unreachable) are returned as they are.
func (l *TemporalLauncher) ReuseSnapshot(ctx context.Context, workflowID, temporalRunID string) (ReuseSnapshot, error) {
	v, err := l.client.QueryWorkflow(ctx, workflowID, temporalRunID, ReuseQueryName)
	if err != nil {
		var (
			nf     *serviceerror.NotFound
			failed *serviceerror.QueryFailed
			inv    *serviceerror.InvalidArgument
		)
		if errors.As(err, &nf) || errors.As(err, &failed) || errors.As(err, &inv) {
			return ReuseSnapshot{}, fmt.Errorf("%w: %w", ErrSnapshotUnavailable, err)
		}
		return ReuseSnapshot{}, fmt.Errorf("query reuse snapshot: %w", err)
	}
	var s ReuseSnapshot
	if err := v.Get(&s); err != nil {
		return ReuseSnapshot{}, fmt.Errorf("%w: decode: %w", ErrSnapshotUnavailable, err)
	}
	return s, nil
}

// ErrSnapshotsUnsupported means the service's launcher cannot query
// snapshots.
var ErrSnapshotsUnsupported = errors.New("reuse snapshots are not supported by this launcher")

// ReuseSnapshot reads the reuse snapshot of run runID (namespace nsID)
// from Temporal, by its recorded workflow and Temporal run IDs.
func (s *Service) ReuseSnapshot(ctx context.Context, nsID, runID uuid.UUID) (ReuseSnapshot, error) {
	q, ok := s.launcher.(SnapshotQuerier)
	if !ok {
		return ReuseSnapshot{}, ErrSnapshotsUnsupported
	}
	r, err := s.q.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: runID})
	if err != nil {
		return ReuseSnapshot{}, fmt.Errorf("get run: %w", err)
	}
	if !r.TemporalRunID.Valid {
		return ReuseSnapshot{}, fmt.Errorf("%w: the run never started", ErrSnapshotUnavailable)
	}
	return q.ReuseSnapshot(ctx, r.WorkflowID, r.TemporalRunID.String)
}
