package orchestrator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// wantBefore checks that event a was logged before event b.
func wantBefore(t *testing.T, h *harness, a, b string) {
	t.Helper()
	h.store.mu.Lock()
	events := slices.Clone(h.store.events)
	h.store.mu.Unlock()
	ia, ib := slices.Index(events, a), slices.Index(events, b)
	if ia < 0 || ib < 0 || ia > ib {
		t.Fatalf("want %q before %q, events %v", a, b, events)
	}
}

func wantCanceled(t *testing.T, err error) {
	t.Helper()
	var canceled *temporal.CanceledError
	if !errors.As(err, &canceled) {
		t.Fatalf("workflow error %v, want cancelled", err)
	}
}

// longTask heartbeats every 10ms until cancelled.
func longTask(id string) *ajsv1.TaskSpec {
	return pyTask(id, timeouts(time.Hour, time.Second))
}

// Temporal's test environment resolves a cancelled activity at once, without
// honouring WaitForCancellation, so the tests below check outcomes only. The
// dev-server tests (devserver_test.go) check that the run's final index write
// waits for the activity to return.

func TestCancelPropagatesToRunningTasks(t *testing.T) {
	h := newHarness(t, spec("c", []*ajsv1.TaskSpec{longTask("long"), pyTask("after")}, edge("long", "after")), nil)
	h.tasks["long"] = waitForCancel(h.store, "long")
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, 2*time.Second)
	_, err := h.run()
	wantCanceled(t, err)
	wantRows(t, h, map[string]string{"long#1": "cancelled", "after#1": "skipped"})
	wantFinal(t, h, runs.StatusCancelled, "")
}

func TestRunTimeoutCancelsRunningTasks(t *testing.T) {
	s := spec("t", []*ajsv1.TaskSpec{longTask("long"), pyTask("after")}, edge("long", "after"))
	s.RunTimeout = durationpb.New(3 * time.Second)
	h := newHarness(t, s, nil)
	h.tasks["long"] = waitForCancel(h.store, "long")
	_, err := h.run()
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != ErrTypeRunFailed {
		t.Fatalf("workflow error %v", err)
	}
	wantRows(t, h, map[string]string{"long#1": "cancelled", "after#1": "skipped"})
	wantFinal(t, h, runs.StatusFailed, "run timed out after 3s")
}

func TestRequiredTaskFailureCancelsSiblingsAndWaits(t *testing.T) {
	h := newHarness(t, spec("f", []*ajsv1.TaskSpec{
		pyTask("broken", retry(1, 0)),
		longTask("long"),
		pyTask("after"),
	}, edge("broken", "after"), edge("long", "after")), map[string]taskFunc{
		"broken": func(context.Context, TaskInput) (map[string]any, error) {
			time.Sleep(20 * time.Millisecond) // let long start
			return nil, retryable("boom")
		},
	})
	h.tasks["long"] = waitForCancel(h.store, "long")
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantRows(t, h, map[string]string{"broken#1": "failed", "long#1": "cancelled", "after#1": "skipped"})
	wantFinal(t, h, runs.StatusFailed, "task broken failed: boom")
}

// ---- backoff runs independently per task ----------------------------------------

func TestBackoffDoesNotBlockOtherTasks(t *testing.T) {
	var aCalls int
	h := newHarness(t, spec("b", []*ajsv1.TaskSpec{
		pyTask("a", retry(2, time.Hour)),
		pyTask("b"),
		pyTask("c"),
	}, edge("b", "c")), map[string]taskFunc{
		"a": func(context.Context, TaskInput) (map[string]any, error) {
			aCalls++
			if aCalls == 1 {
				return nil, retryable("later")
			}
			return nil, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	a := h.store.attemptRows("a")
	c := h.store.attemptRows("c")
	if len(a) != 2 || len(c) != 1 {
		t.Fatalf("a rows %d, c rows %d", len(a), len(c))
	}
	if !c[0].FinishedAt.Time.Before(a[1].StartedAt.Time) {
		t.Fatalf("c finished at %v, after a's retry started at %v", c[0].FinishedAt.Time, a[1].StartedAt.Time)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestCancelDuringBackoff(t *testing.T) {
	h := newHarness(t, spec("b", []*ajsv1.TaskSpec{pyTask("a", retry(5, time.Hour))}), map[string]taskFunc{
		"a": func(context.Context, TaskInput) (map[string]any, error) { return nil, retryable("later") },
	})
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, 10*time.Minute)
	_, err := h.run()
	wantCanceled(t, err)
	if n := len(h.calls.of("a")); n != 1 {
		t.Fatalf("a ran %d times, want no attempt after the cancel", n)
	}
	f := h.store.final()
	if f.Status != runs.StatusCancelled {
		t.Fatalf("final %q", f.Status)
	}
	a := h.store.attemptRows("a")
	if d := f.FinishedAt.Sub(a[0].FinishedAt.Time); d > 15*time.Minute {
		t.Fatalf("cancel took %v of workflow time, want it to cut the 1h backoff", d)
	}
}

func TestRunTimeoutDuringBackoff(t *testing.T) {
	s := spec("b", []*ajsv1.TaskSpec{pyTask("a", retry(5, time.Hour))})
	s.RunTimeout = durationpb.New(10 * time.Minute)
	h := newHarness(t, s, map[string]taskFunc{
		"a": func(context.Context, TaskInput) (map[string]any, error) { return nil, retryable("later") },
	})
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if n := len(h.calls.of("a")); n != 1 {
		t.Fatalf("a ran %d times", n)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 10m0s")
}

// ---- before the graph runs ------------------------------------------------------

func TestLoadFailureFailsTheRun(t *testing.T) {
	h := newHarness(t, spec("l", []*ajsv1.TaskSpec{pyTask("a")}), nil)
	h.store.loadErrs = 100
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantFinal(t, h, runs.StatusFailed, "load run: get run: database unavailable")
	if len(h.calls.of("a")) != 0 || len(h.store.started) != 0 {
		t.Fatal("nothing may run after a failed load")
	}
}

func TestInvalidSpecFailsTheRun(t *testing.T) {
	cases := map[string]string{
		"not json":     `{`,
		"unknown task": `{"specFormat":1,"name":"x","tasks":[{"id":"a","kind":"TASK_KIND_PYTHON","function":"m:a"}],"edges":[{"from":"a","to":"zz"}]}`,
		"cycle": `{"specFormat":1,"name":"x","tasks":[{"id":"a","kind":"TASK_KIND_PYTHON","function":"m:a"},` +
			`{"id":"b","kind":"TASK_KIND_PYTHON","function":"m:b"}],"edges":[{"from":"a","to":"b"},{"from":"b","to":"a"}]}`,
		"newer format": `{"specFormat":2,"name":"x"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, spec("x", []*ajsv1.TaskSpec{pyTask("a")}), nil)
			h.store.spec = []byte(body)
			if _, err := h.run(); err == nil {
				t.Fatal("want failure")
			}
			wantFinal(t, h, runs.StatusFailed, "load run:")
		})
	}
}

func TestCancelDuringLoad(t *testing.T) {
	h := newHarness(t, spec("l", []*ajsv1.TaskSpec{pyTask("a")}), nil)
	h.store.loadWait = true
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, time.Second)
	_, err := h.run()
	wantCanceled(t, err)
	wantFinal(t, h, runs.StatusCancelled, "")
}

func TestRunDeadlineCountsFromWorkflowStart(t *testing.T) {
	s := spec("l", []*ajsv1.TaskSpec{pyTask("a")})
	s.RunTimeout = durationpb.New(2 * time.Second)
	h := newHarness(t, s, nil)
	h.store.loadErrs = 3 // retries take 1s + 2s + 4s of workflow time
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 2s")
	if len(h.calls.of("a")) != 0 {
		t.Fatal("no task may start after the deadline")
	}
}

func TestIndexFailureDoesNotFailTheRun(t *testing.T) {
	h := newHarness(t, spec("l", []*ajsv1.TaskSpec{pyTask("a")}), nil)
	h.store.startErr = errors.New("index down")
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

// ---- routing and task input ------------------------------------------------------

func TestTasksRunOnTheJobsQueue(t *testing.T) {
	queues := map[string]bool{}
	for _, job := range []string{"billing", "reports"} {
		h := newHarness(t, spec(job, []*ajsv1.TaskSpec{pyTask("a"), pyTask("b")}), nil)
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		want := TaskQueueFor(testNS.String(), job)
		for _, q := range h.calls.q {
			if q != want {
				t.Fatalf("job %s: task ran on %q, want %q", job, q, want)
			}
			queues[q] = true
		}
	}
	if len(queues) != 2 {
		t.Fatalf("queues %v, want one per job", queues)
	}
}

func TestQueueOverride(t *testing.T) {
	h := newHarnessWithConfig(t, spec("j", []*ajsv1.TaskSpec{pyTask("a")}), nil, Config{TaskQueueOverride: "local-dev"})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if h.calls.q[0] != "local-dev" {
		t.Fatalf("queue %q", h.calls.q[0])
	}
}

func TestKeyedIdempotency(t *testing.T) {
	var mu sync.Mutex
	failedOnce := map[int]bool{}
	h := newHarness(t, spec("k", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("ids")),
		pyTask("charge", fanOutOver("list", "ids", "id", 1), retry(3, 0),
			idempotency(ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_KEYED, "{run_id}-{task_id}")),
	}, edge("list", "charge")), map[string]taskFunc{
		"list": succeed(map[string]any{"ids": []any{"x", "y", "z"}}),
		"charge": func(_ context.Context, in TaskInput) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			if !failedOnce[*in.ItemIndex] {
				failedOnce[*in.ItemIndex] = true
				return nil, retryable("flaky")
			}
			return nil, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	byItem := map[int]map[string]bool{}
	for _, in := range h.calls.of("charge") {
		if in.IdempotencyMode != "keyed" {
			t.Fatalf("mode %q", in.IdempotencyMode)
		}
		if byItem[*in.ItemIndex] == nil {
			byItem[*in.ItemIndex] = map[string]bool{}
		}
		byItem[*in.ItemIndex][in.IdempotencyKey] = true
	}
	all := map[string]bool{}
	for i, keys := range byItem {
		if len(keys) != 1 {
			t.Fatalf("item %d had keys %v across attempts, want one", i, keys)
		}
		for k := range keys {
			all[k] = true
			if !strings.HasPrefix(k, testRun.String()+"-charge:") {
				t.Fatalf("key %q", k)
			}
		}
	}
	if len(all) != 3 {
		t.Fatalf("keys %v, want one per item", all)
	}
}

func TestBadIdempotencyKeyFailsWithoutRetry(t *testing.T) {
	h := newHarness(t, spec("k", []*ajsv1.TaskSpec{
		pyTask("a", retry(5, 0), idempotency(ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_KEYED, "{nope}")),
	}), nil)
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if len(h.calls.of("a")) != 0 {
		t.Fatal("the activity must not run with an unresolvable key")
	}
	wantRows(t, h, map[string]string{"a#1": "failed"})
	wantFinal(t, h, runs.StatusFailed, "unknown placeholder {nope}")
}

func TestApprovalTasksAreNotSupportedYet(t *testing.T) {
	gate := &ajsv1.TaskSpec{Id: "gate", Kind: ajsv1.TaskKind_TASK_KIND_APPROVAL}
	h := newHarness(t, spec("a", []*ajsv1.TaskSpec{gate}), nil)
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantFinal(t, h, runs.StatusFailed, "not supported yet")
}
