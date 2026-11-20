package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// QueryReuseSnapshot is the RunJob query that returns a run's task states
// and the outputs of its succeeded tasks. RetryRun uses it to decide which
// outputs a retry from a task reuses: Temporal's execution state is the
// source of truth, never the run index. It also answers for closed runs
// (Temporal replays the history on a worker).
const QueryReuseSnapshot = runs.ReuseQueryName

// The snapshot and reuse types are shared with the API (package runs).
type (
	// ReuseSnapshot is what QueryReuseSnapshot returns.
	ReuseSnapshot = runs.ReuseSnapshot
	// SnapshotTask is one task in a ReuseSnapshot.
	SnapshotTask = runs.SnapshotTask
	// Reuse is the frozen reuse set of a retry from a task, recorded on
	// the new run and returned by LoadRun, so the workflow reads it from
	// its history.
	Reuse = runs.Reuse
	// ReusedTask is one reused task.
	ReusedTask = runs.ReusedTask
)

// reuseSnapshot answers QueryReuseSnapshot. It reads state only.
func (r *runner) reuseSnapshot() (ReuseSnapshot, error) {
	if r.g == nil {
		return ReuseSnapshot{}, errors.New("the run's task graph was never loaded")
	}
	out := ReuseSnapshot{Tasks: make(map[string]SnapshotTask, len(r.g.IDs()))}
	for _, id := range r.g.IDs() {
		st := SnapshotTask{State: r.g.State(id).String()}
		if r.g.State(id) == StateSucceeded {
			st.Outputs = r.g.Outputs(id)
			if st.Outputs == nil {
				st.Outputs = map[string]any{}
			}
			if tr := r.fan[id]; tr != nil && tr.fanOut {
				st.FanOut, st.ItemCount = true, len(tr.items)
			}
		}
		out.Tasks[id] = st
	}
	return out, nil
}

// restoreReused marks the reused tasks of a retry succeeded with their
// recorded outputs, before anything is scheduled. Tasks are restored in
// TopoOrder, so a task's upstream tasks are settled before its condition
// edges are evaluated: a pending descendant is skipped only when a
// condition on a reused output is false, as it was in the retried run.
func (r *runner) restoreReused(ctx workflow.Context) error {
	reuse := r.loaded.Reuse
	if reuse == nil {
		return nil
	}
	if r.g.Task(reuse.FromTaskID) == nil {
		return fmt.Errorf("task %q is not in the job spec", reuse.FromTaskID)
	}
	for id := range reuse.Tasks {
		if r.g.Task(id) == nil {
			return fmt.Errorf("reused task %q is not in the job spec", id)
		}
	}
	at := workflow.Now(ctx)
	again := r.g.Descendants(reuse.FromTaskID)
	for _, id := range r.g.TopoOrder() {
		rt, ok := reuse.Tasks[id]
		if !ok {
			continue
		}
		if slices.Contains(again, id) {
			return fmt.Errorf("task %q runs again and cannot be reused", id)
		}
		for _, up := range r.g.Upstream(id) {
			if r.g.State(up) != StateSucceeded {
				return fmt.Errorf("reused task %q depends on %q, which is not reused", id, up)
			}
		}
		if r.g.State(id) != StatePending {
			return fmt.Errorf("reused task %q was %s by an upstream condition", id, r.g.State(id))
		}
		outputs := rt.Outputs
		if outputs == nil {
			outputs = map[string]any{}
		}
		skipped := r.g.Succeed(id, outputs)
		r.indexReused(id, at, outputs)
		for _, s := range skipped {
			r.indexSkipped(s)
		}
	}
	if st := r.g.State(reuse.FromTaskID); st != StatePending {
		return fmt.Errorf("task %s was %s by the reused outputs", reuse.FromTaskID, st)
	}
	return nil
}

// indexReused records a reused task as a succeeded attempt 1 that did not
// run, with the outputs it reused.
func (r *runner) indexReused(id string, at time.Time, outputs map[string]any) {
	data, err := json.Marshal(outputs)
	if err != nil {
		data = nil
	}
	r.local(r.bg, ActivityTaskAttempt, TaskAttemptUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: id, Attempt: 1,
		Status: taskSucceeded, StartedAt: &at, FinishedAt: &at, Outputs: data,
		ReusedFromRunID: r.loaded.Reuse.FromRunID,
	})
}
