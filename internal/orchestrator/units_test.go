package orchestrator

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

func TestTaskQueueFor(t *testing.T) {
	a := TaskQueueFor("ns-1", "billing")
	if a != "ajs.ns-1.billing" {
		t.Fatalf("queue %q", a)
	}
	distinct := map[string]bool{
		a:                               true,
		TaskQueueFor("ns-1", "reports"): true,
		TaskQueueFor("ns-2", "billing"): true,
	}
	if len(distinct) != 3 {
		t.Fatalf("queues collide: %v", distinct)
	}
}

func TestExpandKey(t *testing.T) {
	args := map[string]any{"user": "u-1", "amount": 12.5, "tags": []any{"b", "a"}, "meta": map[string]any{"z": 1, "a": true}}
	cases := []struct {
		template string
		item     int
		want     string
		err      string
	}{
		{"{run_id}-{task_id}", -1, "r1-pay", ""},
		{"{run_id}/{input.user}/{input.amount}", -1, "r1/u-1/12.5", ""},
		{"{input.tags}|{input.meta}", -1, `["b","a"]|{"a":true,"z":1}`, ""},
		{"{run_id}-{item_index}", 3, "r1-3", ""},
		{"{run_id}-{task_id}", 3, "r1-pay:3", ""}, // no {item_index}: index appended
		// Item values need not be unique, so the item input does not replace
		// the index.
		{"{run_id}-{input.item}", 2, "r1-x:2", ""},
		{"{run_id}-{input.user}", 2, "r1-u-1:2", ""},
		{"{item_index}-{input.item}", 2, "2-x", ""},
		{"plain", -1, "plain", ""},
		{"{attempt}", -1, "", "unknown placeholder {attempt}"},
		{"{input.missing}", -1, "", `input "missing" is not an argument`},
		{"{run_id", -1, "", "unmatched {"},
		{"run_id}", -1, "", "unmatched }"},
	}
	for _, tc := range cases {
		t.Run(tc.template, func(t *testing.T) {
			a := map[string]any{"item": "x"}
			for k, v := range args {
				a[k] = v
			}
			got, err := ExpandKey(tc.template, KeyParams{RunID: "r1", TaskID: "pay", ItemIndex: tc.item, Args: a})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRetryPolicy(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		p := policyFor(&ajsv1.TaskSpec{})
		if p.maxAttempts != 0 || p.initial != time.Second || p.coefficient != 2 || p.maxInterval != 100*time.Second {
			t.Fatalf("policy %+v", p)
		}
		if p.exhausted(1000) {
			t.Fatal("zero attempts means unlimited")
		}
	})
	t.Run("intervals and cap", func(t *testing.T) {
		p := policyFor(&ajsv1.TaskSpec{Retry: &ajsv1.RetryPolicy{
			MaximumAttempts: 5, InitialInterval: durationpb.New(2 * time.Second),
			BackoffCoefficient: 3, MaximumInterval: durationpb.New(10 * time.Second),
		}})
		var got []time.Duration
		for a := 1; a <= 4; a++ {
			got = append(got, p.backoff(a))
		}
		want := []time.Duration{2 * time.Second, 6 * time.Second, 10 * time.Second, 10 * time.Second}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("backoff %v, want %v", got, want)
		}
		if p.exhausted(4) || !p.exhausted(5) {
			t.Fatal("five attempts")
		}
	})
	t.Run("not idempotent runs once", func(t *testing.T) {
		p := policyFor(&ajsv1.TaskSpec{
			Retry:       &ajsv1.RetryPolicy{MaximumAttempts: 9},
			Idempotency: &ajsv1.Idempotency{Mode: ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_NOT_IDEMPOTENT},
		})
		if !p.exhausted(1) {
			t.Fatal("want one attempt")
		}
	})
}

func TestRetryable(t *testing.T) {
	p := policyFor(&ajsv1.TaskSpec{Retry: &ajsv1.RetryPolicy{NonRetryableErrors: []string{"ValueError"}}})
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"application error", temporal.NewApplicationError("x", "IOError"), true},
		{"non-retryable flag", temporal.NewNonRetryableApplicationError("x", "IOError", nil), false},
		{"listed type", temporal.NewApplicationError("x", "ValueError"), false},
		{"wrapped listed type", fmt.Errorf("activity: %w", temporal.NewApplicationError("x", "ValueError")), false},
		{"cancelled", temporal.NewCanceledError(), false},
		{"timeout", temporal.NewTimeoutError(0, nil), true},
		{"plain error", errors.New("x"), true},
	}
	for _, tc := range cases {
		if got := p.retryable(tc.err); got != tc.want {
			t.Errorf("%s: retryable %v, want %v", tc.name, got, tc.want)
		}
	}
}

func value(t *testing.T, v any) *structpb.Value {
	t.Helper()
	out, err := structpb.NewValue(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConditions(t *testing.T) {
	cases := []struct {
		op    ajsv1.ConditionOp
		value any
		got   any
		want  bool
	}{
		{ajsv1.ConditionOp_CONDITION_OP_EQUALS, "bug", "bug", true},
		{ajsv1.ConditionOp_CONDITION_OP_EQUALS, 3, 3.0, true},
		{ajsv1.ConditionOp_CONDITION_OP_EQUALS, map[string]any{"a": 1}, map[string]any{"a": 1}, true},
		{ajsv1.ConditionOp_CONDITION_OP_EQUALS, "bug", "other", false},
		{ajsv1.ConditionOp_CONDITION_OP_NOT_EQUALS, "bug", "other", true},
		{ajsv1.ConditionOp_CONDITION_OP_IN, []any{"a", "b"}, "b", true},
		{ajsv1.ConditionOp_CONDITION_OP_IN, []any{"a", "b"}, "c", false},
		{ajsv1.ConditionOp_CONDITION_OP_IN, "not a list", "a", false},
		{ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil, true, true},
		{ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil, "true", false},
		{ajsv1.ConditionOp_CONDITION_OP_IS_FALSE, nil, false, true},
		{ajsv1.ConditionOp_CONDITION_OP_IS_FALSE, nil, nil, false},
	}
	for _, tc := range cases {
		c := &ajsv1.Condition{Op: tc.op}
		if tc.value != nil {
			c.Value = value(t, tc.value)
		}
		if got := evalCondition(c, tc.got); got != tc.want {
			t.Errorf("%s %v on %v = %v, want %v", tc.op, tc.value, tc.got, got, tc.want)
		}
	}
}

func TestGraphReadinessAndSkips(t *testing.T) {
	g, err := NewGraph(spec("g", []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("ok")),
		pyTask("b"),
		pyTask("c", fromOutput("x", "b", "y")), // implied edge b -> c
		pyTask("d"),
		pyTask("e"),
	},
		condEdge("a", "b", "ok", ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil),
		edge("a", "d"), edge("c", "e"), edge("d", "e"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Ready(); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("ready %v", got)
	}
	g.Start("a")
	skipped := g.Succeed("a", map[string]any{"ok": false})
	if !reflect.DeepEqual(skipped, []string{"b", "c", "e"}) {
		t.Fatalf("skipped %v", skipped)
	}
	if got := g.Ready(); !reflect.DeepEqual(got, []string{"d"}) {
		t.Fatalf("ready %v", got)
	}
}

func TestGraphFailurePropagates(t *testing.T) {
	g, err := NewGraph(spec("g", []*ajsv1.TaskSpec{pyTask("a"), pyTask("b"), pyTask("c")}, edge("a", "b"), edge("b", "c")))
	if err != nil {
		t.Fatal(err)
	}
	g.Start("a")
	if got := g.Fail("a"); !reflect.DeepEqual(got, []string{"b", "c"}) {
		t.Fatalf("skipped %v", got)
	}
}

func TestGraphValidation(t *testing.T) {
	cases := map[string]*ajsv1.JobSpec{
		"no tasks":       spec("g", nil),
		"duplicate task": spec("g", []*ajsv1.TaskSpec{pyTask("a"), pyTask("a")}),
		"unknown edge":   spec("g", []*ajsv1.TaskSpec{pyTask("a")}, edge("a", "zz")),
		"self edge":      spec("g", []*ajsv1.TaskSpec{pyTask("a")}, edge("a", "a")),
		"cycle":          spec("g", []*ajsv1.TaskSpec{pyTask("a"), pyTask("b")}, edge("a", "b"), edge("b", "a")),
		"unknown output source": spec("g", []*ajsv1.TaskSpec{
			pyTask("a", fromOutput("x", "nope", "y")),
		}),
	}
	for name, s := range cases {
		if _, err := NewGraph(s); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestGraphArgs(t *testing.T) {
	g, err := NewGraph(spec("g", []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("n")),
		pyTask("b", fromOutput("n", "a", "n"), fromInput("present", "p"), fromInput("absent", "missing"), literal("lit", "v")),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Args("b", nil, nil, false); err == nil {
		t.Fatal("reading the output of a task that has not succeeded must fail")
	}
	g.Start("a")
	g.Succeed("a", map[string]any{"n": 2.0})
	args, err := g.Args("b", map[string]any{"p": "q"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"n": 2.0, "present": "q", "lit": "v"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args %v, want %v (a missing job input is left out)", args, want)
	}
}

func TestFanOutItemsMustBeAList(t *testing.T) {
	g, err := NewGraph(spec("g", []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("xs")),
		pyTask("b", fanOutOver("a", "xs", "x", 0)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	g.Start("a")
	g.Succeed("a", map[string]any{"xs": "not a list"})
	if _, err := g.FanOutItems("b", nil); !errors.Is(err, errBinding) {
		t.Fatalf("err %v", err)
	}
}

func TestMergeItemOutputs(t *testing.T) {
	got := MergeItemOutputs([]*ajsv1.TaskOutput{{Name: "size"}, {Name: "none"}},
		[]map[string]any{{"size": 1.0}, {"size": 2.0, "extra": true}})
	want := map[string]any{"size": []any{1.0, 2.0}, "none": []any{nil, nil}, "extra": []any{nil, true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
