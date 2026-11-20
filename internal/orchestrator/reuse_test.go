package orchestrator

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

var sourceRun = uuid.MustParse("00000000-0000-4000-8000-0000000000aa")

func withReuse(t *testing.T, h *harness, from string, tasks map[string]map[string]any) {
	t.Helper()
	r := Reuse{FromRunID: sourceRun.String(), FromTaskID: from, Tasks: map[string]ReusedTask{}}
	for id, out := range tasks {
		r.Tasks[id] = ReusedTask{Outputs: out}
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	h.store.reuse = data
}

func (h *harness) snapshot() ReuseSnapshot {
	h.t.Helper()
	v, err := h.env.QueryWorkflow(QueryReuseSnapshot)
	if err != nil {
		h.t.Fatalf("query: %v", err)
	}
	var s ReuseSnapshot
	if err := v.Get(&s); err != nil {
		h.t.Fatal(err)
	}
	return s
}

func TestGraphOrderHelpers(t *testing.T) {
	g, err := NewGraph(spec("g", []*ajsv1.TaskSpec{
		pyTask("z"), pyTask("a"), pyTask("m", fromOutput("x", "z", "x")), pyTask("b"), pyTask("end"),
	}, edge("a", "b"), edge("b", "end"), edge("m", "end")))
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if got := g.TopoOrder(); !slices.Equal(got, []string{"a", "b", "z", "m", "end"}) {
			t.Fatalf("TopoOrder = %v", got)
		}
	}
	if got := g.Upstream("end"); !slices.Equal(got, []string{"b", "m"}) {
		t.Fatalf("Upstream(end) = %v", got)
	}
	if got := g.Upstream("m"); !slices.Equal(got, []string{"z"}) {
		t.Fatalf("Upstream(m) = %v (binding edge)", got)
	}
	if got := g.Descendants("a"); !slices.Equal(got, []string{"a", "b", "end"}) {
		t.Fatalf("Descendants(a) = %v", got)
	}
}

func TestRetryFromTaskReusesUpstreamOutputs(t *testing.T) {
	s := spec("linear", []*ajsv1.TaskSpec{
		pyTask("fetch", withOutputs("text")),
		pyTask("summarize", fromOutput("text", "fetch", "text"), withOutputs("summary")),
		pyTask("store", fromOutput("summary", "summarize", "summary")),
	}, edge("fetch", "summarize"), edge("summarize", "store"))
	h := newHarness(t, s, map[string]taskFunc{"summarize": succeed(map[string]any{"summary": "short"})})
	withReuse(t, h, "summarize", map[string]map[string]any{"fetch": {"text": "reused text"}})
	if _, err := h.run(); err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := len(h.calls.of("fetch")); n != 0 {
		t.Fatalf("fetch ran %d time(s); it is reused", n)
	}
	sum := h.calls.of("summarize")
	if len(sum) != 1 || sum[0].Args["text"] != "reused text" {
		t.Fatalf("summarize calls = %+v", sum)
	}
	if st := h.calls.of("store"); len(st) != 1 || st[0].Args["summary"] != "short" {
		t.Fatalf("store calls = %+v", st)
	}
	rows := h.store.attemptRows("fetch")
	if len(rows) != 1 || rows[0].Status != taskSucceeded || rows[0].ReusedFromRunID == nil ||
		*rows[0].ReusedFromRunID != sourceRun || string(rows[0].Outputs) != `{"text":"reused text"}` {
		t.Fatalf("fetch index rows = %+v", rows)
	}
	if got := h.store.final().Status; got != "succeeded" {
		t.Fatalf("run = %s", got)
	}
	// The retry's own snapshot carries the reused outputs on, so a retry of
	// a retry reuses them again.
	if snap := h.snapshot(); !reflect.DeepEqual(snap.Tasks["fetch"].Outputs, map[string]any{"text": "reused text"}) {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestRetryFromTaskConditionsAndJoins(t *testing.T) {
	// classify -(category == "bug")-> open_issue -> notify
	// classify -(category in ["question"])-> answer
	// side (independent, optional) -> notify (join)
	build := func() *ajsv1.JobSpec {
		return spec("cond", []*ajsv1.TaskSpec{
			pyTask("classify", withOutputs("category")),
			pyTask("open_issue", fromOutput("category", "classify", "category"), withOutputs("issue")),
			pyTask("answer"),
			pyTask("side", withOutputs("note"), optional),
			pyTask("notify", fromOutput("issue", "open_issue", "issue"), fromOutput("note", "side", "note")),
		},
			condEdge("classify", "open_issue", "category", ajsv1.ConditionOp_CONDITION_OP_EQUALS, "bug"),
			condEdge("classify", "answer", "category", ajsv1.ConditionOp_CONDITION_OP_IN, []any{"question"}),
			edge("open_issue", "notify"), edge("side", "notify"),
		)
	}

	t.Run("true condition on a reused output runs the retried task", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{
			"open_issue": succeed(map[string]any{"issue": "ISSUE-1"}),
			"side":       succeed(map[string]any{"note": "fresh"}),
		})
		withReuse(t, h, "open_issue", map[string]map[string]any{"classify": {"category": "bug"}})
		if _, err := h.run(); err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(h.calls.of("classify")) != 0 || len(h.calls.of("answer")) != 0 {
			t.Fatalf("classify or answer ran: %+v", h.calls.list)
		}
		if oi := h.calls.of("open_issue"); len(oi) != 1 || oi[0].Args["category"] != "bug" {
			t.Fatalf("open_issue = %+v", oi)
		}
		// side is not a descendant of open_issue and was not reused: it
		// runs again, and notify joins both branches.
		n := h.calls.of("notify")
		if len(h.calls.of("side")) != 1 || len(n) != 1 || n[0].Args["issue"] != "ISSUE-1" || n[0].Args["note"] != "fresh" {
			t.Fatalf("notify = %+v", n)
		}
		if h.store.rows()["answer#1"] != taskSkipped {
			t.Fatalf("answer not indexed skipped: %v", h.store.rows())
		}
	})

	t.Run("join of a reused and a re-run branch", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{"open_issue": succeed(map[string]any{"issue": "ISSUE-2"})})
		withReuse(t, h, "open_issue", map[string]map[string]any{
			"classify": {"category": "bug"}, "side": {"note": "reused note"},
		})
		if _, err := h.run(); err != nil {
			t.Fatalf("run: %v", err)
		}
		if len(h.calls.of("side")) != 0 {
			t.Fatal("side ran; it is reused")
		}
		if n := h.calls.of("notify"); len(n) != 1 || n[0].Args["note"] != "reused note" || n[0].Args["issue"] != "ISSUE-2" {
			t.Fatalf("notify = %+v", n)
		}
	})

	t.Run("false condition on a reused output fails the retry", func(t *testing.T) {
		h := newHarness(t, build(), nil)
		withReuse(t, h, "answer", map[string]map[string]any{"classify": {"category": "bug"}})
		_, err := h.run()
		if err == nil || !strings.Contains(err.Error(), "retry: task answer was skipped by the reused outputs") {
			t.Fatalf("err = %v", err)
		}
		if len(h.calls.list) != 0 {
			t.Fatalf("tasks ran: %+v", h.calls.list)
		}
	})
}

func TestRetryFromTaskFanOut(t *testing.T) {
	build := func() *ajsv1.JobSpec {
		return spec("fan", []*ajsv1.TaskSpec{
			pyTask("list", withOutputs("urls")),
			pyTask("fetch", fanOutOver("list", "urls", "url", 2), withOutputs("size")),
			pyTask("total", fromOutput("sizes", "fetch", "size")),
		}, edge("list", "fetch"), edge("fetch", "total"))
	}
	fetch := func(fail string) taskFunc {
		return func(_ context.Context, in TaskInput) (map[string]any, error) {
			if in.Args["url"] == fail {
				return nil, temporal.NewNonRetryableApplicationError("boom", "ValueError", nil)
			}
			return map[string]any{"size": len(fmt.Sprint(in.Args["url"]))}, nil
		}
	}

	t.Run("snapshot of a fully succeeded fan-out keeps item order", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{
			"list":  succeed(map[string]any{"urls": []any{"ccc", "a", "bb"}}),
			"fetch": fetch(""),
		})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		f := h.snapshot().Tasks["fetch"]
		if f.State != "succeeded" || !f.FanOut || f.ItemCount != 3 ||
			!reflect.DeepEqual(f.Outputs, map[string]any{"size": []any{float64(3), float64(1), float64(2)}}) {
			t.Fatalf("fetch snapshot = %+v", f)
		}
	})

	t.Run("snapshot of a partially failed fan-out is not a success", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{
			"list":  succeed(map[string]any{"urls": []any{"a", "bad", "cc"}}),
			"fetch": fetch("bad"),
		})
		if _, err := h.run(); err == nil {
			t.Fatal("want the run to fail")
		}
		snap := h.snapshot()
		if f := snap.Tasks["fetch"]; f.State != "failed" || f.Outputs != nil {
			t.Fatalf("fetch snapshot = %+v", f)
		}
		if snap.Tasks["list"].State != "succeeded" || snap.Tasks["total"].State != "skipped" {
			t.Fatalf("snapshot = %+v", snap)
		}
	})

	t.Run("zero-item fan-out snapshot", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{"list": succeed(map[string]any{"urls": []any{}})})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		f := h.snapshot().Tasks["fetch"]
		if f.State != "succeeded" || !f.FanOut || f.ItemCount != 0 || !reflect.DeepEqual(f.Outputs, map[string]any{"size": []any{}}) {
			t.Fatalf("fetch snapshot = %+v", f)
		}
	})

	t.Run("reused fan-out is not run again and keeps its order", func(t *testing.T) {
		h := newHarness(t, build(), nil)
		withReuse(t, h, "total", map[string]map[string]any{
			"list":  {"urls": []any{"ccc", "a", "bb"}},
			"fetch": {"size": []any{3, 1, 2}},
		})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		if len(h.calls.of("list")) != 0 || len(h.calls.of("fetch")) != 0 {
			t.Fatalf("reused tasks ran: %+v", h.calls.list)
		}
		tot := h.calls.of("total")
		if len(tot) != 1 || !reflect.DeepEqual(tot[0].Args["sizes"], []any{float64(3), float64(1), float64(2)}) {
			t.Fatalf("total = %+v", tot)
		}
	})

	t.Run("reused zero-item fan-out", func(t *testing.T) {
		h := newHarness(t, build(), nil)
		withReuse(t, h, "total", map[string]map[string]any{"list": {"urls": []any{}}, "fetch": {"size": []any{}}})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		if tot := h.calls.of("total"); len(tot) != 1 || !reflect.DeepEqual(tot[0].Args["sizes"], []any{}) {
			t.Fatalf("total = %+v", tot)
		}
	})

	t.Run("a fan-out not reused runs all its items again", func(t *testing.T) {
		h := newHarness(t, build(), map[string]taskFunc{"fetch": fetch("")})
		withReuse(t, h, "fetch", map[string]map[string]any{"list": {"urls": []any{"a", "bb"}}})
		if _, err := h.run(); err != nil {
			t.Fatal(err)
		}
		if n := len(h.calls.of("fetch")); n != 2 {
			t.Fatalf("fetch items run = %d, want 2", n)
		}
	})
}

func TestRetryFromTaskRejectsInconsistentReuse(t *testing.T) {
	s := spec("linear", []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("x")), pyTask("b", withOutputs("y")), pyTask("c"),
	}, edge("a", "b"), edge("b", "c"))
	tests := []struct {
		name  string
		from  string
		tasks map[string]map[string]any
		want  string
	}{
		{"reused task without its upstream", "c", map[string]map[string]any{"b": {"y": 1}}, `reused task "b" depends on "a", which is not reused`},
		{"retried task reused", "b", map[string]map[string]any{"a": {"x": 1}, "b": {"y": 1}}, `task "b" runs again and cannot be reused`},
		{"descendant reused", "a", map[string]map[string]any{"c": {}}, `task "c" runs again and cannot be reused`},
		{"unknown from task", "nope", map[string]map[string]any{}, `task "nope" is not in the job spec`},
		{"unknown reused task", "b", map[string]map[string]any{"zzz": {}}, `reused task "zzz" is not in the job spec`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, s, nil)
			withReuse(t, h, tc.from, tc.tasks)
			_, err := h.run()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if len(h.calls.list) != 0 {
				t.Fatalf("tasks ran: %+v", h.calls.list)
			}
			if got := h.store.final(); got.Status != "failed" || !strings.HasPrefix(got.Error.String, "retry: ") {
				t.Fatalf("final = %+v", got)
			}
		})
	}
}

func TestTaskInputsAreIndexedRedacted(t *testing.T) {
	s := spec("in", []*ajsv1.TaskSpec{
		pyTask("call", fromInput("ticket", "ticket"), literal("api_key", "synthetic-key"),
			literal("note", "Bearer abcdefghijkl")),
	})
	h := newHarness(t, s, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	var running []byte
	for _, a := range h.store.attempts {
		if a.TaskID == "call" && a.Status == taskRunning {
			running = a.Inputs
		}
	}
	var got map[string]any
	if err := json.Unmarshal(running, &got); err != nil {
		t.Fatalf("inputs %q: %v", running, err)
	}
	if got["ticket"] != "synthetic" || got["api_key"] != "[redacted]" || got["note"] != "[redacted]" {
		t.Fatalf("indexed inputs = %v", got)
	}
	// The task itself still gets the real values.
	if c := h.calls.of("call"); c[0].Args["api_key"] != "synthetic-key" {
		t.Fatalf("task args = %v", c[0].Args)
	}
}
