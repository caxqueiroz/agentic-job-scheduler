package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the orchestrator's metrics.
const MeterName = "github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"

// runDurationBuckets span a run of seconds to one that waits a week for an
// approval, in seconds.
var runDurationBuckets = []float64{1, 5, 15, 30, 60, 300, 900, 1800, 3600, 10800, 21600, 86400, 259200, 604800}

// Metrics records run metrics. Only activities record them, after their
// index write succeeded: workflow code would count again on every replay.
// A nil *Metrics records nothing.
type Metrics struct {
	runsFinished metric.Int64Counter
	runDuration  metric.Float64Histogram
	runsLate     metric.Int64Counter
	taskAttempts metric.Int64Counter
	llmTokens    metric.Int64Counter
	llmCost      metric.Int64Counter
}

// knownErrorTypes are the error types ajs itself assigns: the
// orchestrator's and the Python SDK's (sdk/python/src/ajs: errors.py,
// worker.py, runtime.py, agent.py). Any other type
// (a task's own exception class, say) is labelled "other", which keeps the
// label's values few and keeps user class names out of metrics.
var knownErrorTypes = map[string]bool{
	ErrTypeBinding: true, ErrTypeIdempotencyKey: true, ErrTypeInvalidApproval: true, ErrTypeInvalidResult: true,
	ErrTypeUnsupportedFanOut: true, ErrTypeUnsupportedKind: true, ErrTypeRateLimited: true, "ProviderError": true,
	ErrTypeEventNotReceived: true, ErrTypeEventWaitUnavailable: true, ErrTypeInvalidEvent: true,
	"ModelRefusal": true, "AgentConfigError": true, "InvalidModelOutput": true, "InvalidToolArguments": true,
	"ToolError": true, "ToolTimeout": true, "UnknownTool": true, "InvalidInput": true, "Timeout": true,
	"InvalidTaskInput": true, "InvalidOutput": true, "OutputTooLarge": true, "AgentTaskError": true,
}

// errorTypeLabel is the error_type label of an attempt's error type.
func errorTypeLabel(t string) string {
	switch {
	case t == "":
		return "none"
	case knownErrorTypes[t]:
		return t
	default:
		return "other"
	}
}

// countedAttemptStatuses are the statuses of attempts that ran and ended.
var countedAttemptStatuses = map[string]bool{"succeeded": true, "failed": true, "cancelled": true}

// NewMetrics creates the instruments on m.
func NewMetrics(m metric.Meter) (*Metrics, error) {
	var (
		x   Metrics
		err error
	)
	if x.runsFinished, err = m.Int64Counter("ajs_runs_finished",
		metric.WithDescription("Runs that ended, by status and trigger.")); err != nil {
		return nil, fmt.Errorf("create runs finished counter: %w", err)
	}
	if x.runDuration, err = m.Float64Histogram("ajs_run_duration", metric.WithUnit("s"),
		metric.WithDescription("Time from a run's start to its end."),
		metric.WithExplicitBucketBoundaries(runDurationBuckets...)); err != nil {
		return nil, fmt.Errorf("create run duration histogram: %w", err)
	}
	if x.runsLate, err = m.Int64Counter("ajs_runs_late",
		metric.WithDescription("Runs that went past their job's late_after.")); err != nil {
		return nil, fmt.Errorf("create runs late counter: %w", err)
	}
	if x.taskAttempts, err = m.Int64Counter("ajs_task_attempts",
		metric.WithDescription("Task attempts that ran and ended, by status and error type.")); err != nil {
		return nil, fmt.Errorf("create task attempts counter: %w", err)
	}
	if x.llmTokens, err = m.Int64Counter("ajs_llm_tokens",
		metric.WithDescription("Language model tokens used by task attempts, by direction.")); err != nil {
		return nil, fmt.Errorf("create tokens counter: %w", err)
	}
	if x.llmCost, err = m.Int64Counter("ajs_llm_cost_pusd",
		metric.WithDescription("Cost of priced language model calls, in pico-USD (10^-12 US dollars).")); err != nil {
		return nil, fmt.Errorf("create cost counter: %w", err)
	}
	return &x, nil
}

// runEnded records a finish write's result: a row means this write ended
// the run; no row means it was already terminal, and nothing is recorded.
func (m *Metrics) runEnded(ctx context.Context, status string, started, finished pgtype.Timestamptz, trigger string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var d time.Duration
	if started.Valid && finished.Valid {
		d = max(finished.Time.Sub(started.Time), 0)
	}
	m.runFinished(ctx, status, trigger, d)
	return nil
}

func (m *Metrics) runFinished(ctx context.Context, status, trigger string, d time.Duration) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(attribute.String("status", status), attribute.String("trigger", trigger))
	m.runsFinished.Add(ctx, 1, attrs)
	m.runDuration.Record(ctx, d.Seconds(), attrs)
}

// runLate counts a run the index just flagged late. Its only label is the
// trigger: no run, namespace or job label.
func (m *Metrics) runLate(ctx context.Context, trigger string) {
	if m == nil {
		return
	}
	m.runsLate.Add(ctx, 1, metric.WithAttributes(attribute.String("trigger", trigger)))
}

// taskAttempt records an attempt that ran and ended, and its usage. Skipped
// tasks never ran, and an attempt reused from an earlier run was counted
// when it ran, so neither is recorded.
func (m *Metrics) taskAttempt(ctx context.Context, u TaskAttemptUpdate) {
	if m == nil || !countedAttemptStatuses[u.Status] || u.ReusedFromRunID != "" {
		return
	}
	m.taskAttempts.Add(ctx, 1, metric.WithAttributes(
		attribute.String("status", u.Status), attribute.String("error_type", errorTypeLabel(u.ErrorType))))
	// Usage comes from the worker: implausible numbers are not indexed, and
	// would break monotonic counters.
	if !u.Usage.valid() {
		return
	}
	m.llmTokens.Add(ctx, u.Usage.InputTokens, metric.WithAttributes(attribute.String("direction", "input")))
	m.llmTokens.Add(ctx, u.Usage.OutputTokens, metric.WithAttributes(attribute.String("direction", "output")))
	if u.Usage.CostPusd != nil {
		m.llmCost.Add(ctx, *u.Usage.CostPusd)
	}
}
