package fga

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope for OpenFGA client metrics.
const MeterName = "github.com/caxqueiroz/agentic-job-scheduler/internal/fga"

// Metrics records OpenFGA request counts and latencies. A nil *Metrics is a
// no-op.
type Metrics struct {
	requests metric.Int64Counter
	duration metric.Float64Histogram
}

// NewMetrics creates the OpenFGA instruments on m.
func NewMetrics(m metric.Meter) (*Metrics, error) {
	reqs, err := m.Int64Counter("ajs_fga_requests",
		metric.WithDescription("OpenFGA API requests by operation and outcome."))
	if err != nil {
		return nil, fmt.Errorf("create fga requests counter: %w", err)
	}
	dur, err := m.Float64Histogram("ajs_fga_request_duration_seconds",
		metric.WithUnit("s"),
		metric.WithDescription("OpenFGA API request duration in seconds."))
	if err != nil {
		return nil, fmt.Errorf("create fga duration histogram: %w", err)
	}
	return &Metrics{requests: reqs, duration: dur}, nil
}

// Observe records one completed OpenFGA call.
func (m *Metrics) Observe(ctx context.Context, op, outcome string, d time.Duration) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("op", op),
		attribute.String("outcome", outcome),
	)
	m.requests.Add(ctx, 1, attrs)
	m.duration.Record(ctx, d.Seconds(), attrs)
}
