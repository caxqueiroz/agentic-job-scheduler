package orchestrator

import (
	"errors"
	"math"
	"slices"
	"time"

	"go.temporal.io/sdk/temporal"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// Temporal's activity retry defaults, used for fields a task leaves unset.
const (
	defaultInitialInterval    = time.Second
	defaultBackoffCoefficient = 2.0
	defaultMaxIntervalFactor  = 100
)

// retryPolicy is a task's effective retry policy. The workflow drives
// retries itself (each activity runs with one attempt) so every attempt gets
// its own index row; this mirrors Temporal's semantics.
type retryPolicy struct {
	// maxAttempts counts the first attempt; 0 means no limit.
	maxAttempts   int
	initial       time.Duration
	coefficient   float64
	maxInterval   time.Duration
	nonRetryable  []string
	notIdempotent bool
}

func policyFor(t *ajsv1.TaskSpec) retryPolicy {
	r := t.GetRetry()
	p := retryPolicy{
		maxAttempts:  int(r.GetMaximumAttempts()),
		initial:      r.GetInitialInterval().AsDuration(),
		coefficient:  r.GetBackoffCoefficient(),
		maxInterval:  r.GetMaximumInterval().AsDuration(),
		nonRetryable: r.GetNonRetryableErrors(),
	}
	if r.GetInitialInterval() == nil || p.initial <= 0 {
		p.initial = defaultInitialInterval
	}
	if p.coefficient < 1 {
		p.coefficient = defaultBackoffCoefficient
	}
	if r.GetMaximumInterval() == nil || p.maxInterval <= 0 {
		p.maxInterval = defaultMaxIntervalFactor * p.initial
	}
	if t.GetIdempotency().GetMode() == ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_NOT_IDEMPOTENT {
		p.maxAttempts = 1
		p.notIdempotent = true
	}
	return p
}

// backoff is the wait after the given failed attempt (1-based) before the
// next one: min(initial * coefficient^(attempt-1), maxInterval).
func (p retryPolicy) backoff(attempt int) time.Duration {
	d := float64(p.initial) * math.Pow(p.coefficient, float64(attempt-1))
	if d > float64(p.maxInterval) || math.IsInf(d, 0) || math.IsNaN(d) {
		return p.maxInterval
	}
	return time.Duration(d)
}

// exhausted reports whether no attempt is left after attempt.
func (p retryPolicy) exhausted(attempt int) bool {
	return p.maxAttempts > 0 && attempt >= p.maxAttempts
}

// retryable reports whether err may be retried, as Temporal decides for
// activities: cancellations and non-retryable application errors are final;
// timeouts, panics and other errors are retried.
func (p retryPolicy) retryable(err error) bool {
	if err == nil {
		return false
	}
	var canceled *temporal.CanceledError
	if errors.As(err, &canceled) {
		return false
	}
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		if app.NonRetryable() {
			return false
		}
		if slices.Contains(p.nonRetryable, app.Type()) {
			return false
		}
	}
	return true
}
