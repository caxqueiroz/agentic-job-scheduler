package orchestrator

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// The deadline passes while skipped-task rows are written (their writes are
// retried for 3s of workflow time). The task that became ready at the same
// time must not start after the deadline.
func TestDeadlineDuringSkipWritesStopsNewTasks(t *testing.T) {
	s := spec("slow-skip", []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("go")),
		pyTask("branch"),
		pyTask("next"),
	},
		condEdge("a", "branch", "go", ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil),
		edge("a", "next"),
	)
	s.RunTimeout = durationpb.New(2 * time.Second)
	h := newHarness(t, s, map[string]taskFunc{"a": succeed(map[string]any{"go": false})})
	h.store.skipErr, h.store.skipErrTask = errors.New("index down"), "branch"
	if _, err := h.run(); err == nil {
		t.Fatal("want the run to time out")
	}
	if n := len(h.calls.of("next")); n != 0 {
		t.Fatalf("next started %d times after the deadline", n)
	}
	// next never started: it is recorded as skipped, not dispatched and cancelled.
	if rows := h.store.rows(); rows["next#1"] != "skipped" {
		t.Fatalf("rows %v, want next#1 skipped", rows)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 2s")
}

// Same, but nothing is left to run: the run must not report success once
// its deadline has passed.
func TestDeadlineDuringSkipWritesIsNotSuccess(t *testing.T) {
	s := spec("slow-skip-end", []*ajsv1.TaskSpec{pyTask("a", withOutputs("go")), pyTask("branch")},
		condEdge("a", "branch", "go", ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil))
	s.RunTimeout = durationpb.New(2 * time.Second)
	h := newHarness(t, s, map[string]taskFunc{"a": succeed(map[string]any{"go": false})})
	h.store.skipErr, h.store.skipErrTask = errors.New("index down"), "branch"
	if _, err := h.run(); err == nil {
		t.Fatal("want the run to time out")
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 2s")
}

// A fan-out of three items, one at a time, is interrupted while item 0 runs.
// The task ends cancelled, items 1 and 2 are recorded as skipped, and the
// downstream task is skipped.
func TestInterruptedFanOutIsFinalized(t *testing.T) {
	fanSpec := func(name string) *ajsv1.JobSpec {
		return spec(name, []*ajsv1.TaskSpec{
			pyTask("list", withOutputs("ids")),
			pyTask("fan", fanOutOver("list", "ids", "id", 1), timeouts(time.Hour, time.Second)),
			pyTask("after"),
		}, edge("list", "fan"), edge("fan", "after"))
	}
	cases := []struct {
		name   string
		spec   func() *ajsv1.JobSpec
		cancel bool
		status string
		errMsg string
	}{
		{name: "cancel", spec: func() *ajsv1.JobSpec { return fanSpec("fan-cancel") }, cancel: true, status: runs.StatusCancelled},
		{name: "run timeout", spec: func() *ajsv1.JobSpec {
			s := fanSpec("fan-timeout")
			s.RunTimeout = durationpb.New(3 * time.Second)
			return s
		}, status: runs.StatusFailed, errMsg: "run timed out after 3s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.spec(), map[string]taskFunc{
				"list": succeed(map[string]any{"ids": []any{"x", "y", "z"}}),
			})
			h.tasks["fan"] = waitForCancel(h.store, "fan")
			if tc.cancel {
				h.env.RegisterDelayedCallback(h.env.CancelWorkflow, 2*time.Second)
			}
			_, err := h.run()
			if err == nil {
				t.Fatal("want the run to end with an error")
			}
			if n := len(h.calls.of("fan")); n != 1 {
				t.Fatalf("fan items started %d times, want 1", n)
			}
			wantRows(t, h, map[string]string{
				"list#1": "succeeded", "fan[0]#1": "cancelled", "fan[1]#1": "skipped", "fan[2]#1": "skipped",
				"after#1": "skipped",
			})
			wantFinal(t, h, tc.status, tc.errMsg)
		})
	}
}
