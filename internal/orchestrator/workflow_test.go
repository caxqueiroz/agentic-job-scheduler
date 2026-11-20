package orchestrator

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func wantRows(t *testing.T, h *harness, want map[string]string) {
	t.Helper()
	if got := h.store.rows(); !reflect.DeepEqual(got, want) {
		t.Fatalf("task rows:\n got %v\nwant %v", got, want)
	}
}

func wantFinal(t *testing.T, h *harness, status, errPart string) {
	t.Helper()
	f := h.store.final()
	if f.Status != status {
		t.Fatalf("final status %q, want %q (error %q)", f.Status, status, f.Error.String)
	}
	if errPart == "" && f.Error.Valid {
		t.Fatalf("final error %q, want none", f.Error.String)
	}
	if !strings.Contains(f.Error.String, errPart) {
		t.Fatalf("final error %q, want it to contain %q", f.Error.String, errPart)
	}
}

func retryable(msg string) error { return temporal.NewApplicationError(msg, "Flaky") }

func TestLinear(t *testing.T) {
	h := newHarness(t, spec("linear", []*ajsv1.TaskSpec{
		pyTask("fetch", fromInput("ticket", "ticket"), withOutputs("text")),
		pyTask("summarize", fromOutput("text", "fetch", "text"), literal("words", 10), withOutputs("summary")),
		pyTask("store", fromOutput("summary", "summarize", "summary")),
	}, edge("fetch", "summarize"), edge("summarize", "store")), map[string]taskFunc{
		"fetch":     succeed(map[string]any{"text": "hello"}),
		"summarize": succeed(map[string]any{"summary": "hi"}),
	})
	res, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != runs.StatusSucceeded {
		t.Fatalf("status %q", res.Status)
	}
	wantRows(t, h, map[string]string{"fetch#1": "succeeded", "summarize#1": "succeeded", "store#1": "succeeded"})
	wantFinal(t, h, runs.StatusSucceeded, "")
	if len(h.store.started) != 1 {
		t.Fatalf("run started writes: %d", len(h.store.started))
	}
	if got := h.calls.of("fetch")[0].Args; mustJSON(got) != `{"ticket":"synthetic"}` {
		t.Fatalf("fetch args %s", mustJSON(got))
	}
	if got := h.calls.of("summarize")[0].Args; mustJSON(got) != `{"text":"hello","words":10}` {
		t.Fatalf("summarize args %s", mustJSON(got))
	}
	if got := h.calls.of("store")[0].Args; mustJSON(got) != `{"summary":"hi"}` {
		t.Fatalf("store args %s", mustJSON(got))
	}
	in := h.calls.of("fetch")[0]
	if in.Function != "jobs:fetch" || in.Kind != "python" || in.Attempt != 1 || in.ItemIndex != nil ||
		in.RunID != testRun.String() || in.IdempotencyMode != "idempotent" || in.IdempotencyKey != "" {
		t.Fatalf("task input %+v", in)
	}
	// Succeeded attempts carry their outputs into the index; others none.
	for task, want := range map[string]string{"fetch": `{"text":"hello"}`, "summarize": `{"summary":"hi"}`, "store": `{}`} {
		rows := h.store.attemptRows(task)
		if len(rows) != 1 || string(rows[0].Outputs) != want {
			t.Fatalf("%s index outputs = %v, want %s", task, rows, want)
		}
	}
}

func TestFanOutIn(t *testing.T) {
	var running, peak atomic.Int32
	h := newHarness(t, spec("fan", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("urls")),
		pyTask("fetch", fanOutOver("list", "urls", "url", 2), withOutputs("size")),
		pyTask("total", fromOutput("sizes", "fetch", "size")),
	}, edge("list", "fetch"), edge("fetch", "total")), map[string]taskFunc{
		"list": succeed(map[string]any{"urls": []any{"a", "bb", "ccc", "dddd", "eeeee"}}),
		"fetch": func(_ context.Context, in TaskInput) (map[string]any, error) {
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			running.Add(-1)
			return map[string]any{"size": len(in.Args["url"].(string))}, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(h.calls.of("total")[0].Args); got != `{"sizes":[1,2,3,4,5]}` {
		t.Fatalf("total args %s (fan-in must be ordered by item index)", got)
	}
	if p := peak.Load(); p > 2 {
		t.Fatalf("max_parallel 2 exceeded: %d at once", p)
	}
	rows := h.store.rows()
	for _, id := range []string{"fetch[0]#1", "fetch[4]#1"} {
		if rows[id] != "succeeded" {
			t.Fatalf("row %s = %q (rows %v)", id, rows[id], rows)
		}
	}
	for _, in := range h.calls.of("fetch") {
		if in.ItemIndex == nil {
			t.Fatal("fan-out item without item_index")
		}
	}
	if rows := h.store.attemptRows("fetch[2]"); len(rows) != 1 || string(rows[0].Outputs) != `{"size":3}` {
		t.Fatalf("fetch[2] index outputs = %v, want its own item's outputs", rows)
	}
}

func TestEmptyFanOutRunsZeroTimes(t *testing.T) {
	h := newHarness(t, spec("fan", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("urls")),
		pyTask("fetch", fanOutOver("list", "urls", "url", 0), withOutputs("size")),
		pyTask("total", fromOutput("sizes", "fetch", "size")),
	}, edge("list", "fetch"), edge("fetch", "total")), map[string]taskFunc{
		"list": succeed(map[string]any{"urls": []any{}}),
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if n := len(h.calls.of("fetch")); n != 0 {
		t.Fatalf("fetch ran %d times", n)
	}
	if got := mustJSON(h.calls.of("total")[0].Args); got != `{"sizes":[]}` {
		t.Fatalf("total args %s", got)
	}
}

func TestConditional(t *testing.T) {
	h := newHarness(t, spec("cond", []*ajsv1.TaskSpec{
		pyTask("classify", withOutputs("category", "urgent")),
		pyTask("answer"),
		pyTask("open_issue"),
		pyTask("page"),
		pyTask("followup"),
		pyTask("notify"),
	},
		condEdge("classify", "answer", "category", ajsv1.ConditionOp_CONDITION_OP_IN, []any{"question", "other"}),
		condEdge("classify", "open_issue", "category", ajsv1.ConditionOp_CONDITION_OP_EQUALS, "bug"),
		condEdge("classify", "page", "urgent", ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil),
		condEdge("classify", "notify", "category", ajsv1.ConditionOp_CONDITION_OP_NOT_EQUALS, "spam"),
		edge("answer", "followup"),
	), map[string]taskFunc{
		"classify": succeed(map[string]any{"category": "bug", "urgent": false}),
	})
	res, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{
		"classify#1": "succeeded", "open_issue#1": "succeeded", "notify#1": "succeeded",
		"answer#1": "skipped", "page#1": "skipped", "followup#1": "skipped",
	})
	if res.Tasks["followup"] != "skipped" || res.Tasks["open_issue"] != "succeeded" {
		t.Fatalf("result tasks %v", res.Tasks)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestRetryThenSuccess(t *testing.T) {
	var n atomic.Int32
	h := newHarness(t, spec("retry", []*ajsv1.TaskSpec{pyTask("flaky", retry(3, 0))}), map[string]taskFunc{
		"flaky": func(context.Context, TaskInput) (map[string]any, error) {
			if n.Add(1) < 3 {
				return nil, retryable("try again")
			}
			return nil, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{"flaky#1": "failed", "flaky#2": "failed", "flaky#3": "succeeded"})
	rows := h.store.attemptRows("flaky")
	// Temporal's defaults: 1s, then 2s.
	for i, want := range []time.Duration{time.Second, 2 * time.Second} {
		gap := rows[i+1].StartedAt.Time.Sub(rows[i].FinishedAt.Time)
		if gap != want {
			t.Fatalf("backoff before attempt %d = %v, want %v", i+2, gap, want)
		}
	}
	if !strings.Contains(rows[0].Error.String, "try again") {
		t.Fatalf("attempt error %q", rows[0].Error.String)
	}
	for i, in := range h.calls.of("flaky") {
		if in.Attempt != i+1 {
			t.Fatalf("call %d has attempt %d", i, in.Attempt)
		}
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestRetryThenFailure(t *testing.T) {
	h := newHarness(t, spec("retry", []*ajsv1.TaskSpec{
		pyTask("flaky", retry(3, time.Second)),
		pyTask("after"),
	}, edge("flaky", "after")), map[string]taskFunc{
		"flaky": func(context.Context, TaskInput) (map[string]any, error) { return nil, retryable("still broken") },
	})
	_, err := h.run()
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != ErrTypeRunFailed {
		t.Fatalf("workflow error %v", err)
	}
	wantRows(t, h, map[string]string{
		"flaky#1": "failed", "flaky#2": "failed", "flaky#3": "failed", "after#1": "skipped",
	})
	wantFinal(t, h, runs.StatusFailed, "task flaky failed: still broken")
}

func TestNoRetry(t *testing.T) {
	cases := []struct {
		name string
		opts []func(*ajsv1.TaskSpec)
		err  error
	}{
		{"non-retryable error", []func(*ajsv1.TaskSpec){retry(5, 0)},
			temporal.NewNonRetryableApplicationError("bad input", "ValueError", nil)},
		{"type listed as non-retryable", []func(*ajsv1.TaskSpec){retry(5, 0, "ValueError")},
			temporal.NewApplicationError("bad input", "ValueError")},
		{"not idempotent", []func(*ajsv1.TaskSpec){
			retry(5, 0), idempotency(ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_NOT_IDEMPOTENT, ""),
		}, retryable("side effect")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, spec("j", []*ajsv1.TaskSpec{pyTask("t", tc.opts...)}), map[string]taskFunc{
				"t": func(context.Context, TaskInput) (map[string]any, error) { return nil, tc.err },
			})
			if _, err := h.run(); err == nil {
				t.Fatal("want failure")
			}
			wantRows(t, h, map[string]string{"t#1": "failed"})
		})
	}
}

func TestUnlimitedAttemptsEndAtTheRunTimeout(t *testing.T) {
	s := spec("j", []*ajsv1.TaskSpec{pyTask("t", retry(0, time.Second))})
	s.RunTimeout = durationpb.New(10 * time.Second)
	h := newHarness(t, s, map[string]taskFunc{
		"t": func(context.Context, TaskInput) (map[string]any, error) { return nil, retryable("no") },
	})
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if n := len(h.calls.of("t")); n < 3 {
		t.Fatalf("only %d attempts before the deadline", n)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 10s")
}

func TestOptionalTaskFailureDoesNotFailTheRun(t *testing.T) {
	h := newHarness(t, spec("opt", []*ajsv1.TaskSpec{
		pyTask("enrich", optional, retry(1, 0)),
		pyTask("use", fromOutput("x", "enrich", "x")),
		pyTask("other"),
	}, edge("enrich", "use")), map[string]taskFunc{
		"enrich": func(context.Context, TaskInput) (map[string]any, error) { return nil, retryable("down") },
	})
	res, err := h.run()
	if err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{"enrich#1": "failed", "use#1": "skipped", "other#1": "succeeded"})
	if res.Tasks["enrich"] != "failed" {
		t.Fatalf("result tasks %v", res.Tasks)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestTaskTimeoutIsRetried(t *testing.T) {
	var n atomic.Int32
	h := newHarness(t, spec("to", []*ajsv1.TaskSpec{
		pyTask("slow", retry(2, 0), timeouts(time.Second, 0)),
	}), map[string]taskFunc{
		"slow": func(ctx context.Context, _ TaskInput) (map[string]any, error) {
			if n.Add(1) == 1 {
				<-ctx.Done() // the first attempt outlives start_to_close
				return nil, ctx.Err()
			}
			return nil, nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	rows := h.store.attemptRows("slow")
	if len(rows) != 2 || rows[0].Status != "failed" || rows[1].Status != "succeeded" {
		t.Fatalf("rows %+v", rows)
	}
	if !strings.Contains(strings.ToLower(rows[0].Error.String), "timeout") {
		t.Fatalf("attempt 1 error %q", rows[0].Error.String)
	}
}

func TestTaskTimeoutThenFailure(t *testing.T) {
	h := newHarness(t, spec("to", []*ajsv1.TaskSpec{
		pyTask("slow", retry(1, 0), timeouts(time.Second, 0)),
	}), map[string]taskFunc{
		"slow": func(ctx context.Context, _ TaskInput) (map[string]any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantRows(t, h, map[string]string{"slow#1": "failed"})
	wantFinal(t, h, runs.StatusFailed, "task slow failed")
}
