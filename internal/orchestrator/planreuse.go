package orchestrator

import (
	"fmt"
	"slices"
	"sort"
)

// ReuseError says why a retry from a task cannot be planned. The API
// reports it as a failed precondition.
type ReuseError struct{ Reason string }

func (e *ReuseError) Error() string { return e.Reason }

func reuseErr(format string, args ...any) error {
	return &ReuseError{Reason: fmt.Sprintf(format, args...)}
}

// PlanReuse decides what a retry of run fromRunID, starting at task from,
// reuses. snap is the retried run's own Temporal state (QueryReuseSnapshot),
// never the run index.
//
// The retried task and its descendants run again. Every other task that
// succeeded is reused with the outputs it passed downstream; the rest run
// again. The plan is refused when the evidence is incomplete: the snapshot
// does not cover exactly the spec's tasks, the run has not settled, a
// reused task's upstream would not be reused, or an upstream task of from
// did not succeed (retry from that task instead).
func PlanReuse(g *Graph, snap ReuseSnapshot, fromRunID, from string) (*Reuse, error) {
	if g.Task(from) == nil {
		return nil, reuseErr("task %q is not in the job spec", from)
	}
	ids := g.IDs()
	got := make([]string, 0, len(snap.Tasks))
	for id := range snap.Tasks {
		got = append(got, id)
	}
	sort.Strings(got)
	if !slices.Equal(got, ids) {
		return nil, reuseErr("the run's recorded tasks do not match its job spec")
	}
	for _, id := range ids {
		switch snap.Tasks[id].State {
		case "succeeded", "failed", "skipped", "cancelled":
		default:
			return nil, reuseErr("the run has not finished: task %s is %s", id, snap.Tasks[id].State)
		}
	}
	again := g.Descendants(from)
	reuse := &Reuse{FromRunID: fromRunID, FromTaskID: from, Tasks: map[string]ReusedTask{}}
	for _, id := range ids {
		if slices.Contains(again, id) || snap.Tasks[id].State != "succeeded" {
			continue
		}
		out := snap.Tasks[id].Outputs
		if out == nil {
			out = map[string]any{}
		}
		reuse.Tasks[id] = ReusedTask{Outputs: out}
	}
	for id := range reuse.Tasks {
		for _, up := range g.Upstream(id) {
			if _, ok := reuse.Tasks[up]; !ok {
				return nil, reuseErr("the run's state is inconsistent: task %s succeeded but its upstream task %s did not", id, up)
			}
		}
	}
	for _, up := range g.Upstream(from) {
		if _, ok := reuse.Tasks[up]; !ok {
			return nil, reuseErr("upstream task %s %s in this run; retry from %s instead", up, snap.Tasks[up].State, up)
		}
	}
	return reuse, nil
}
