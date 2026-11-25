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
}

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
