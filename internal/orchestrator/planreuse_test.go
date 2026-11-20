package orchestrator

import (
	"errors"
	"slices"
	"strings"
	"testing"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

func TestPlanReuse(t *testing.T) {
	// list -> fetch (fan-out) -> total ; side (optional) -> total
	g, err := NewGraph(spec("plan", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("urls")),
		pyTask("fetch", fanOutOver("list", "urls", "url", 0), withOutputs("size")),
		pyTask("side", optional, withOutputs("note")),
		pyTask("total", fromOutput("sizes", "fetch", "size"), fromOutput("note", "side", "note")),
	}, edge("list", "fetch"), edge("fetch", "total"), edge("side", "total")))
	if err != nil {
		t.Fatal(err)
	}
	ok := func(out map[string]any) SnapshotTask { return SnapshotTask{State: "succeeded", Outputs: out} }
	tests := []struct {
		name   string
		from   string
		tasks  map[string]SnapshotTask
		reused []string
		err    string
	}{
		{
			name: "fan-out fully succeeded is reused",
			from: "total",
			tasks: map[string]SnapshotTask{
				"list":  ok(map[string]any{"urls": []any{"a"}}),
				"fetch": {State: "succeeded", Outputs: map[string]any{"size": []any{1}}, FanOut: true, ItemCount: 1},
				"side":  ok(map[string]any{"note": "n"}), "total": {State: "failed"},
			},
			reused: []string{"fetch", "list", "side"},
		},
		{
			name: "partially failed fan-out is never reused",
			from: "fetch",
			tasks: map[string]SnapshotTask{
				"list": ok(map[string]any{"urls": []any{"a", "b"}}), "fetch": {State: "failed"},
				"side": ok(nil), "total": {State: "skipped"},
			},
			reused: []string{"list", "side"},
		},
		{
			name: "optional failure outside the retried tasks runs again",
			from: "fetch",
			tasks: map[string]SnapshotTask{
				"list": ok(nil), "fetch": {State: "cancelled"}, "side": {State: "failed"}, "total": {State: "skipped"},
			},
			reused: []string{"list"},
		},
		{
			name: "retrying below a failed fan-out",
			from: "total",
			tasks: map[string]SnapshotTask{
				"list": ok(nil), "fetch": {State: "failed"}, "side": ok(nil), "total": {State: "skipped"},
			},
			err: "upstream task fetch failed in this run; retry from fetch instead",
		},
		{
			name:  "missing tasks",
			from:  "total",
			tasks: map[string]SnapshotTask{"list": ok(nil)},
			err:   "do not match its job spec",
		},
		{
			name: "not settled",
			from: "total",
			tasks: map[string]SnapshotTask{
				"list": ok(nil), "fetch": {State: "running"}, "side": ok(nil), "total": {State: "pending"},
			},
			err: "has not finished",
		},
		{
			name: "inconsistent: a success below a failure",
			from: "total",
			tasks: map[string]SnapshotTask{
				"list": {State: "failed"}, "fetch": ok(nil), "side": ok(nil), "total": {State: "skipped"},
			},
			err: "inconsistent",
		},
		{
			name:  "unknown task",
			from:  "nope",
			tasks: map[string]SnapshotTask{},
			err:   `task "nope" is not in the job spec`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := PlanReuse(g, ReuseSnapshot{Tasks: tc.tasks}, sourceRun.String(), tc.from)
			if tc.err != "" {
				var re *ReuseError
				if err == nil || !errors.As(err, &re) || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(r.Tasks))
			for id, rt := range r.Tasks {
				got = append(got, id)
				if rt.Outputs == nil {
					t.Fatalf("task %s has nil outputs", id)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.reused) || r.FromTaskID != tc.from || r.FromRunID != sourceRun.String() {
				t.Fatalf("reuse = %+v, want %v", r, tc.reused)
			}
		})
	}
}
