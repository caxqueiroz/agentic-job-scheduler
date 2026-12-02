package notify

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the alert metrics.
const MeterName = "github.com/caxqueiroz/agentic-job-scheduler/internal/notify"

// TestEvent is the event label of a test alert an admin sent.
const TestEvent = "test"

// Outcomes of an attempt to send an alert: posted, to be retried, given
// up or refused, or dropped without posting (no settings, or nothing left
// to report on).
const (
	OutcomeSent    = "sent"
	OutcomeRetry   = "retry"
	OutcomeFailed  = "failed"
	OutcomeDropped = "dropped"
)

// Metrics counts alerts. Its only labels are the event and the outcome: no
// namespace, job or run label. A nil *Metrics records nothing.
type Metrics struct {
	notifications metric.Int64Counter
}

// NewMetrics creates the instruments on m.
func NewMetrics(m metric.Meter) (*Metrics, error) {
	c, err := m.Int64Counter("ajs_notifications",
		metric.WithDescription("Slack alerts, by event and outcome."))
	if err != nil {
		return nil, fmt.Errorf("create notifications counter: %w", err)
	}
	return &Metrics{notifications: c}, nil
}

// Count records one alert of event with outcome.
func (m *Metrics) Count(ctx context.Context, event, outcome string) {
	if m == nil {
		return
	}
	m.notifications.Add(ctx, 1, metric.WithAttributes(
		attribute.String("event", event), attribute.String("outcome", outcome)))
}
