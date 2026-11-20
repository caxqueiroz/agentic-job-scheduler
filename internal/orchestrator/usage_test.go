package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func llmTask(id string, opts ...func(*ajsv1.TaskSpec)) *ajsv1.TaskSpec {
	t := pyTask(id, opts...)
	t.Kind = ajsv1.TaskKind_TASK_KIND_LLM
	return t
}

func pusd(v int64) *int64 { return &v }

// usageMap is how a Python worker encodes an attempt's usage.
func usageMap(in, out int64, cost *int64, complete bool) map[string]any {
	var c any
	if cost != nil {
		c = *cost
	}
	return map[string]any{
		"input_tokens": in, "output_tokens": out, "cost_pusd": c, "cost_complete": complete,
		"model": "stub-model", "provider": "stub",
		"calls": []any{map[string]any{
			"provider": "stub", "model": "stub-model", "input_tokens": in, "output_tokens": out, "cost_pusd": c,
		}},
	}
}

func envelope(outputs map[string]any, usage map[string]any) map[string]any {
	return map[string]any{"$ajs": 1, "outputs": outputs, "usage": usage}
}

// A failed attempt keeps the usage it incurred, the retry records its own,
// and only the user outputs reach downstream tasks.
func TestUsageOfFailedAndSucceededAttempts(t *testing.T) {
	var n atomic.Int32
	s := spec("usage", []*ajsv1.TaskSpec{
		llmTask("draft", withOutputs("text"), retry(3, time.Second)),
		pyTask("publish", fromOutput("text", "draft", "text")),
	}, edge("draft", "publish"))
	h := newHarness(t, s, map[string]taskFunc{
		"draft": func(context.Context, TaskInput) (map[string]any, error) {
			if n.Add(1) == 1 {
				return nil, temporal.NewApplicationError("model output does not match the schema: /text: type",
					"InvalidModelOutput", map[string]any{usageDetailsKey: usageMap(120, 40, pusd(1_000), true)})
			}
			return envelope(map[string]any{"text": "synthetic draft"}, usageMap(100, 30, pusd(800), true)), nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	rows := h.store.attemptRows("draft")
	if len(rows) != 2 {
		t.Fatalf("got %d attempts", len(rows))
	}
	first, second := rows[0], rows[1]
	if first.Status != "failed" || first.ErrorType.String != "InvalidModelOutput" {
		t.Fatalf("first attempt: status %s, error type %q", first.Status, first.ErrorType.String)
	}
	if first.InputTokens != 120 || first.OutputTokens != 40 || first.CostPusd.Int64 != 1_000 || first.LlmCalls == nil {
		t.Fatalf("first attempt usage: %+v", first)
	}
	if second.InputTokens != 100 || second.OutputTokens != 30 || second.CostPusd.Int64 != 800 || !second.CostComplete {
		t.Fatalf("second attempt usage: %+v", second)
	}
	if second.Model.String != "stub-model" || second.Provider.String != "stub" {
		t.Fatalf("second attempt model %q provider %q", second.Model.String, second.Provider.String)
	}
	var outputs map[string]any
	if err := json.Unmarshal(second.Outputs, &outputs); err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 1 || outputs["text"] != "synthetic draft" {
		t.Fatalf("indexed outputs %v", outputs)
	}
	pub := h.calls.of("publish")
	if len(pub) != 1 || pub[0].Args["text"] != "synthetic draft" {
		t.Fatalf("publish args %+v", pub)
	}
	if got := h.calls.of("draft")[0].OutputSchema; got == nil || got["required"] == nil {
		t.Fatalf("llm task got no output schema: %v", got)
	}
	if pub[0].OutputSchema != nil {
		t.Fatalf("python task got an output schema: %v", pub[0].OutputSchema)
	}
	// Writes without usage (running, skipped, python tasks) count as complete.
	for _, a := range h.store.attempts {
		if a.LlmCalls == nil && !a.CostComplete {
			t.Fatalf("write without usage marked incomplete: %+v", a)
		}
	}
}

// A task's own ApplicationError keeps its details; the worker appends usage
// as a later detail, and it still counts.
func TestUsageInALaterErrorDetail(t *testing.T) {
	h := newHarness(t, spec("later", []*ajsv1.TaskSpec{llmTask("a", retry(1, 0))}), map[string]taskFunc{
		"a": func(context.Context, TaskInput) (map[string]any, error) {
			return nil, temporal.NewNonRetryableApplicationError("stop", "TaskDecided", nil,
				"a task detail", map[string]any{"other": 1}, map[string]any{usageDetailsKey: usageMap(9, 4, pusd(55), true)})
		},
	})
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	row := h.store.attemptRows("a")[0]
	if row.InputTokens != 9 || row.OutputTokens != 4 || row.CostPusd.Int64 != 55 || row.ErrorType.String != "TaskDecided" {
		t.Fatalf("row %+v", row)
	}
}

func TestUnknownResultVersionFailsTheTask(t *testing.T) {
	h := newHarness(t, spec("v", []*ajsv1.TaskSpec{llmTask("a", retry(3, 0))}), map[string]taskFunc{
		"a": succeed(map[string]any{"$ajs": 2, "outputs": map[string]any{}}),
	})
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantRows(t, h, map[string]string{"a#1": "failed"})
	if got := h.store.attemptRows("a")[0].ErrorType.String; got != ErrTypeInvalidResult {
		t.Fatalf("error type %q", got)
	}
	wantFinal(t, h, runs.StatusFailed, "unknown task result version")
}

// Rate-limit errors back off on their own schedule; other errors keep the
// task's backoff.
func TestRateLimitBackoff(t *testing.T) {
	var n atomic.Int32
	h := newHarness(t, spec("rl", []*ajsv1.TaskSpec{llmTask("a", retry(5, time.Second))}), map[string]taskFunc{
		"a": func(context.Context, TaskInput) (map[string]any, error) {
			switch n.Add(1) {
			case 1:
				return nil, temporal.NewApplicationError("rate limited by stub", ErrTypeRateLimited)
			case 2:
				return nil, temporal.NewApplicationError("rate limited by stub", ErrTypeRateLimited,
					map[string]any{"retry_after_s": 30})
			case 3:
				return nil, retryable("connection reset")
			}
			return envelope(nil, nil), nil
		},
	})
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	rows := h.store.attemptRows("a")
	if len(rows) != 4 {
		t.Fatalf("got %d attempts", len(rows))
	}
	// 5s (first rate limit), 30s (provider's Retry-After beats 10s), then the
	// task's own backoff for attempt 3: 1s * 2^2.
	for i, want := range []time.Duration{5 * time.Second, 30 * time.Second, 4 * time.Second} {
		if gap := rows[i+1].StartedAt.Time.Sub(rows[i].FinishedAt.Time); gap != want {
			t.Fatalf("backoff before attempt %d = %v, want %v", i+2, gap, want)
		}
	}
	if rows[0].ErrorType.String != ErrTypeRateLimited || rows[2].ErrorType.String == ErrTypeRateLimited {
		t.Fatalf("error types %q %q", rows[0].ErrorType.String, rows[2].ErrorType.String)
	}
}

func TestRateLimitBackoffSchedule(t *testing.T) {
	tests := []struct {
		n     int
		after time.Duration
		want  time.Duration
	}{
		{1, 0, 5 * time.Second},
		{2, 0, 10 * time.Second},
		{3, time.Second, 20 * time.Second},
		{2, time.Minute, time.Minute},
		{8, 0, 10 * time.Minute},
		{1000, 0, 10 * time.Minute},
		{1, time.Hour, 10 * time.Minute},
		{0, 0, 5 * time.Second},
	}
	for _, tt := range tests {
		if got := rateLimitBackoff(tt.n, tt.after); got != tt.want {
			t.Errorf("rateLimitBackoff(%d, %v) = %v, want %v", tt.n, tt.after, got, tt.want)
		}
	}
}

func TestRateLimitedDetection(t *testing.T) {
	tests := []struct {
		name    string
		err     error
		limited bool
		after   time.Duration
	}{
		{"plain", errors.New("x"), false, 0},
		{"other type", temporal.NewApplicationError("x", "ToolError"), false, 0},
		{"no details", temporal.NewApplicationError("x", ErrTypeRateLimited), true, 0},
		{"retry after", temporal.NewApplicationError("x", ErrTypeRateLimited, map[string]any{"retry_after_s": 1.5}), true, 1500 * time.Millisecond},
		{"negative", temporal.NewApplicationError("x", ErrTypeRateLimited, map[string]any{"retry_after_s": -3}), true, 0},
		{"huge", temporal.NewApplicationError("x", ErrTypeRateLimited, map[string]any{"retry_after_s": 1e12}), true, rateLimitMax},
		{"bad details", temporal.NewApplicationError("x", ErrTypeRateLimited, "soon"), true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limited, after := rateLimited(tt.err)
			if limited != tt.limited || after != tt.after {
				t.Fatalf("got %v %v, want %v %v", limited, after, tt.limited, tt.after)
			}
		})
	}
}

func TestDecodeResult(t *testing.T) {
	tests := []struct {
		name      string
		raw       map[string]any
		outputs   int
		withUsage bool
		wantErr   bool
	}{
		{"nil is no outputs", nil, 0, false, false},
		{"plain outputs", map[string]any{"a": 1, "b": 2}, 2, false, false},
		{"envelope", envelope(map[string]any{"a": 1}, usageMap(1, 2, nil, false)), 1, true, false},
		{"envelope without outputs", map[string]any{"$ajs": 1}, 0, false, false},
		{"negative usage is dropped", envelope(nil, usageMap(-1, 2, nil, true)), 0, false, false},
		{"unknown version", map[string]any{"$ajs": 7}, 0, false, true},
		{"bad usage", map[string]any{"$ajs": 1, "usage": "lots"}, 0, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := decodeResult(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err != nil {
				return
			}
			if len(res.Outputs) != tt.outputs || (res.Usage != nil) != tt.withUsage {
				t.Fatalf("got %+v", res)
			}
		})
	}
}

func TestOutputSchema(t *testing.T) {
	str, _ := structpb.NewStruct(map[string]any{"type": "string"})
	task := &ajsv1.TaskSpec{Outputs: []*ajsv1.TaskOutput{{Name: "a", Schema: str}, {Name: "b"}}}
	got := OutputSchema(task)
	props, _ := got["properties"].(map[string]any)
	if got["type"] != "object" || len(props) != 2 || props["a"].(map[string]any)["type"] != "string" {
		t.Fatalf("schema %v", got)
	}
	if req, _ := got["required"].([]any); len(req) != 2 {
		t.Fatalf("required %v", got["required"])
	}
	cfg, _ := structpb.NewStruct(map[string]any{"output_schema": map[string]any{"type": "object"}})
	task.Config = cfg
	if got := OutputSchema(task); len(got) != 1 || got["type"] != "object" {
		t.Fatalf("override %v", got)
	}
	if OutputSchema(&ajsv1.TaskSpec{}) != nil {
		t.Fatal("want nil without outputs")
	}
}

func TestUsageFromError(t *testing.T) {
	withUsage := temporal.NewApplicationError("x", "ModelRefusal", map[string]any{usageDetailsKey: usageMap(5, 6, pusd(7), true)})
	if u := usageFromError(withUsage); u == nil || u.InputTokens != 5 || *u.CostPusd != 7 {
		t.Fatalf("usage %+v", u)
	}
	for _, err := range []error{
		errors.New("plain"),
		temporal.NewApplicationError("x", "ToolError"),
		temporal.NewApplicationError("x", "ToolError", "a string detail"),
		temporal.NewApplicationError("x", "ToolError", map[string]any{usageDetailsKey: "bad"}),
		temporal.NewApplicationError("x", "ToolError", map[string]any{usageDetailsKey: usageMap(-1, 0, nil, true)}),
	} {
		if u := usageFromError(err); u != nil {
			t.Fatalf("%v: got usage %+v", err, u)
		}
	}
}
