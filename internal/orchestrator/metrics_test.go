package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// newTestMetrics returns Metrics on a manual reader.
func newTestMetrics(t *testing.T) (*Metrics, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	m, err := NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return m, reader
}

// point is one data point: a counter's value, or a histogram's count and sum.
type point struct {
	value int64
	count uint64
	sum   float64
}

// readPoint returns the data point of metric name whose attributes are
// exactly attrs (zero if none).
func readPoint(t *testing.T, r *sdkmetric.ManualReader, name string, attrs map[string]string) point {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	want := attribute.NewSet(kvs(attrs)...)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					if dp.Attributes.Equals(&want) {
						return point{value: dp.Value}
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					if dp.Attributes.Equals(&want) {
						return point{count: dp.Count, sum: dp.Sum}
					}
				}
			default:
				t.Fatalf("metric %s has data %T", name, m.Data)
			}
		}
	}
	return point{}
}

func kvs(m map[string]string) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(m))
	for k, v := range m {
		out = append(out, attribute.String(k, v))
	}
	return out
}

func TestIndexRunFinishedCountsOnce(t *testing.T) {
	tests := []struct {
		status, trigger string
		ran             time.Duration
	}{
		{"succeeded", "api", 10 * time.Second},
		{"failed", "webhook", 3 * time.Second},
		{"cancelled", "manual", 0},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			m, reader := newTestMetrics(t)
			done := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
			store := &fakeStore{trigger: tt.trigger, startedAt: done.Add(-tt.ran)}
			a := &Activities{Index: store, Metrics: m}
			u := RunUpdate{NamespaceID: testNS.String(), RunID: uuid.NewString(), Status: tt.status, At: done}
			for range 2 { // a repeated write (a retry, or a run already terminal)
				if err := a.IndexRunFinished(context.Background(), u); err != nil {
					t.Fatal(err)
				}
			}
			labels := map[string]string{"status": tt.status, "trigger": tt.trigger}
			if got := readPoint(t, reader, "ajs_runs_finished", labels).value; got != 1 {
				t.Fatalf("ajs_runs_finished%v = %d, want 1", labels, got)
			}
			h := readPoint(t, reader, "ajs_run_duration", labels)
			if h.count != 1 || h.sum != tt.ran.Seconds() {
				t.Fatalf("ajs_run_duration%v = count %d sum %v, want 1, %v", labels, h.count, h.sum, tt.ran.Seconds())
			}
		})
	}
}

func TestIndexScheduledRunFinishedCounts(t *testing.T) {
	m, reader := newTestMetrics(t)
	store := &fakeScheduledStore{}
	a := &Activities{Scheduled: store, Metrics: m}
	u := ScheduledRunFinish{
		NamespaceID: testNS.String(), JobVersionID: testVersion.String(), RunID: uuid.NewString(),
		WorkflowID: "ajs-x", Status: "failed", At: time.Now(),
	}
	for range 2 {
		if err := a.IndexScheduledRunFinished(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	labels := map[string]string{"status": "failed", "trigger": "schedule"}
	if got := readPoint(t, reader, "ajs_runs_finished", labels).value; got != 1 {
		t.Fatalf("ajs_runs_finished%v = %d, want 1", labels, got)
	}
	if h := readPoint(t, reader, "ajs_run_duration", labels); h.count != 1 || h.sum != 0 {
		t.Fatalf("ajs_run_duration%v = count %d sum %v, want 1, 0", labels, h.count, h.sum)
	}
}

// Without Metrics the activities record nothing and do not fail.
func TestIndexRunFinishedWithoutMetrics(t *testing.T) {
	a := &Activities{Index: &fakeStore{trigger: "api"}}
	if err := a.IndexRunFinished(context.Background(), RunUpdate{
		NamespaceID: testNS.String(), RunID: uuid.NewString(), Status: "succeeded", At: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestErrorTypeLabel(t *testing.T) {
	tests := []struct{ in, want string }{
		{"ToolError", "ToolError"},
		{"Timeout", "Timeout"},
		{"InputBindingError", "InputBindingError"},
		{"InvalidTaskInput", "InvalidTaskInput"},
		{"InvalidOutput", "InvalidOutput"},
		{"OutputTooLarge", "OutputTooLarge"},
		{"AgentTaskError", "AgentTaskError"},
		{"", "none"},
		{"ValueError", "other"},
		{"MyJobsSecretThing", "other"},
	}
	for _, tt := range tests {
		if got := errorTypeLabel(tt.in); got != tt.want {
			t.Errorf("errorTypeLabel(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestIndexTaskAttemptMetrics(t *testing.T) {
	cost := func(v int64) *int64 { return &v }
	usage := func(in, out int64, c *int64) *Usage {
		return &Usage{InputTokens: in, OutputTokens: out, CostPusd: c, CostComplete: c != nil}
	}
	type want struct {
		attempts map[string]string // labels of the one attempt counted; nil: none
		in, out  int64
		cost     int64
	}
	tests := []struct {
		name string
		u    TaskAttemptUpdate
		want want
	}{
		{"succeeded with usage", TaskAttemptUpdate{Status: "succeeded", Usage: usage(100, 20, cost(5000))},
			want{attempts: map[string]string{"status": "succeeded", "error_type": "none"}, in: 100, out: 20, cost: 5000}},
		{"failed tool error", TaskAttemptUpdate{Status: "failed", ErrorType: "ToolError"},
			want{attempts: map[string]string{"status": "failed", "error_type": "ToolError"}}},
		{"failed user exception", TaskAttemptUpdate{Status: "failed", ErrorType: "ValueError"},
			want{attempts: map[string]string{"status": "failed", "error_type": "other"}}},
		{"cancelled", TaskAttemptUpdate{Status: "cancelled"},
			want{attempts: map[string]string{"status": "cancelled", "error_type": "none"}}},
		{"running", TaskAttemptUpdate{Status: "running"}, want{}},
		{"waiting", TaskAttemptUpdate{Status: "waiting"}, want{}},
		{"skipped", TaskAttemptUpdate{Status: "skipped"}, want{}},
		{"reused from an earlier run", TaskAttemptUpdate{Status: "succeeded", ReusedFromRunID: uuid.NewString(),
			Usage: usage(100, 20, cost(5000))}, want{}},
		{"unpriced usage", TaskAttemptUpdate{Status: "succeeded", Usage: usage(7, 3, nil)},
			want{attempts: map[string]string{"status": "succeeded", "error_type": "none"}, in: 7, out: 3}},
		// The index ignores implausible usage; so do the metrics.
		{"invalid usage", TaskAttemptUpdate{Status: "succeeded", Usage: usage(-5, 3, cost(-1))},
			want{attempts: map[string]string{"status": "succeeded", "error_type": "none"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, reader := newTestMetrics(t)
			a := &Activities{Index: &fakeStore{}, Metrics: m}
			now := time.Now()
			tt.u.NamespaceID, tt.u.RunID, tt.u.TaskID, tt.u.Attempt = testNS.String(), uuid.NewString(), "a", 1
			tt.u.StartedAt, tt.u.FinishedAt = &now, &now
			if err := a.IndexTaskAttempt(context.Background(), tt.u); err != nil {
				t.Fatal(err)
			}
			for _, labels := range []map[string]string{
				{"status": "succeeded", "error_type": "none"}, {"status": "failed", "error_type": "ToolError"},
				{"status": "failed", "error_type": "other"}, {"status": "cancelled", "error_type": "none"},
				{"status": tt.u.Status, "error_type": "none"},
			} {
				want := int64(0)
				if tt.want.attempts != nil && labels["status"] == tt.want.attempts["status"] &&
					labels["error_type"] == tt.want.attempts["error_type"] {
					want = 1
				}
				if got := readPoint(t, reader, "ajs_task_attempts", labels).value; got != want {
					t.Errorf("ajs_task_attempts%v = %d, want %d", labels, got, want)
				}
			}
			if got := readPoint(t, reader, "ajs_llm_tokens", map[string]string{"direction": "input"}).value; got != tt.want.in {
				t.Errorf("input tokens = %d, want %d", got, tt.want.in)
			}
			if got := readPoint(t, reader, "ajs_llm_tokens", map[string]string{"direction": "output"}).value; got != tt.want.out {
				t.Errorf("output tokens = %d, want %d", got, tt.want.out)
			}
			if got := readPoint(t, reader, "ajs_llm_cost_pusd", nil).value; got != tt.want.cost {
				t.Errorf("cost = %d, want %d", got, tt.want.cost)
			}
		})
	}
}

// A repeated write of an attempt already terminal changes no row, so the
// attempt, its tokens and its cost are not counted again.
func TestIndexTaskAttemptRepeatNotCounted(t *testing.T) {
	m, reader := newTestMetrics(t)
	store := &fakeStore{}
	a := &Activities{Index: store, Metrics: m}
	c := int64(5000)
	u := TaskAttemptUpdate{
		NamespaceID: testNS.String(), RunID: uuid.NewString(), TaskID: "a", Attempt: 1, Status: "succeeded",
		Usage: &Usage{InputTokens: 100, OutputTokens: 20, CostPusd: &c, CostComplete: true},
	}
	for range 2 {
		if err := a.IndexTaskAttempt(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	if got := readPoint(t, reader, "ajs_task_attempts", map[string]string{"status": "succeeded", "error_type": "none"}).value; got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
	if got := readPoint(t, reader, "ajs_llm_cost_pusd", nil).value; got != 5000 {
		t.Fatalf("cost = %d, want 5000", got)
	}
}

// A task that fails before it runs (here, a fan-out over a value that is
// not a list) is indexed with its error type, so its metric label says why.
func TestPreRunFailureIndexesErrorType(t *testing.T) {
	h := newHarness(t, spec("bind", []*ajsv1.TaskSpec{
		pyTask("list", withOutputs("urls")),
		pyTask("fetch", fanOutOver("list", "urls", "url", 2)),
	}, edge("list", "fetch")), map[string]taskFunc{"list": succeed(map[string]any{"urls": "not a list"})})
	_, _ = h.run()
	rows := h.store.attemptRows("fetch")
	if len(rows) == 0 {
		t.Fatal("no attempt of fetch indexed")
	}
	last := rows[len(rows)-1]
	if last.Status != "failed" || last.ErrorType.String != ErrTypeBinding {
		t.Fatalf("attempt = status %s error_type %q, want failed %s", last.Status, last.ErrorType.String, ErrTypeBinding)
	}
}

func TestRunsLateInstrument(t *testing.T) {
	m, reader := newTestMetrics(t)
	m.runLate(context.Background(), "schedule")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, x := range sm.Metrics {
			if x.Name != "ajs_runs_late" {
				continue
			}
			if x.Description != "Runs that went past their job's late_after." {
				t.Fatalf("description %q", x.Description)
			}
			sum, ok := x.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 1 {
				t.Fatalf("data %+v, want one monotonic counter point", x.Data)
			}
			dp := sum.DataPoints[0]
			want := attribute.NewSet(attribute.String("trigger", "schedule"))
			if dp.Value != 1 || !dp.Attributes.Equals(&want) {
				t.Fatalf("point %v %v, want 1 with only trigger=schedule", dp.Value, dp.Attributes.ToSlice())
			}
			return
		}
	}
	t.Fatal("ajs_runs_late not recorded")
}

// Without Metrics a late write records nothing and does not fail.
func TestRunLateWithoutMetrics(t *testing.T) {
	a := &Activities{Index: &fakeStore{trigger: "api"}}
	if err := a.IndexRunLate(context.Background(), RunLate{
		NamespaceID: testNS.String(), RunID: uuid.NewString(), LateAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}
