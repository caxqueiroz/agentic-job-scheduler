package telemetry

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	temporalotel "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
)

// NewTemporalTracing returns a Temporal interceptor that traces workflows and
// activities with tp and carries the trace across them in Temporal headers,
// in the format every Temporal SDK reads (so Python workers can join).
//
// Failed spans record only the error's kind (an application error's type,
// "Timeout", "Cancelled" or "error"), never its message or a stack trace:
// task errors may hold secrets or personal data. The run's failure view
// keeps the full, redacted explanation.
func NewTemporalTracing(tp trace.TracerProvider) (interceptor.Interceptor, error) {
	i, err := temporalotel.NewTracingInterceptor(tracerOptions(tp))
	if err != nil {
		return nil, fmt.Errorf("create temporal tracing interceptor: %w", err)
	}
	return i, nil
}

// tracerOptions configures the contrib tracer. Baggage is off: a caller's
// baggage would otherwise be stored in the run's history and sent to every
// worker, and nothing here reads it.
func tracerOptions(tp trace.TracerProvider) temporalotel.TracerOptions {
	return temporalotel.TracerOptions{
		Tracer:         tp.Tracer("github.com/caxqueiroz/agentic-job-scheduler/temporal"),
		SpanStarter:    scrubbingStarter,
		DisableBaggage: true,
	}
}

func scrubbingStarter(ctx context.Context, t trace.Tracer, name string, opts ...trace.SpanStartOption) trace.Span {
	_, span := t.Start(ctx, name, opts...)
	return &scrubbedSpan{Span: span}
}

// scrubbedSpan replaces error messages with the error's kind.
type scrubbedSpan struct {
	trace.Span
	kind string
}

// RecordError adds an exception event with only the error's type. The
// caller's options are dropped: they may ask for a stack trace.
func (s *scrubbedSpan) RecordError(err error, _ ...trace.EventOption) {
	if err == nil {
		return
	}
	s.kind = errorKind(err)
	s.AddEvent("exception", trace.WithAttributes(attribute.String("exception.type", s.kind)))
}

// SetStatus drops the description, which is the error's message, and uses
// the recorded kind instead.
func (s *scrubbedSpan) SetStatus(code codes.Code, _ string) {
	if code != codes.Error {
		s.Span.SetStatus(code, "")
		return
	}
	kind := s.kind
	if kind == "" {
		kind = "error"
	}
	s.Span.SetStatus(codes.Error, kind)
}

// errorKind names err without its message. Timeouts and cancellations come
// first: a timeout wraps the last attempt's error, which is not why it ended.
func errorKind(err error) string {
	var to *temporal.TimeoutError
	if errors.As(err, &to) {
		return "Timeout"
	}
	var ce *temporal.CanceledError
	if errors.As(err, &ce) {
		return "Cancelled"
	}
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		if app.Type() == "" {
			return "ApplicationError"
		}
		return app.Type()
	}
	return "error"
}
