package telemetry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	enumspb "go.temporal.io/api/enums/v1"
	temporalotel "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/temporal"
)

func TestErrorKind(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"application error", temporal.NewApplicationError("token sk-synthetic-123 leaked", "ToolError"), "ToolError"},
		{"application error without type", temporal.NewApplicationError("boom", ""), "ApplicationError"},
		{"wrapped application error", fmt.Errorf("wrap: %w", temporal.NewApplicationError("x", "RateLimited")), "RateLimited"},
		{"timeout", temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil), "Timeout"},
		{"timeout after a failed attempt", temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE,
			temporal.NewApplicationError("provider said no", "ProviderError")), "Timeout"},
		{"cancelled", temporal.NewCanceledError(), "Cancelled"},
		{"plain error", errors.New("password=synthetic"), "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := errorKind(tt.err); got != tt.want {
				t.Fatalf("errorKind() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScrubbedSpan(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode codes.Code
		wantDesc string
		wantType string // exception.type of the single event; "" means no event
	}{
		{"app error", temporal.NewApplicationError("secret sk-synthetic-123", "ToolError"), codes.Error, "ToolError", "ToolError"},
		{"plain error", errors.New("password=synthetic"), codes.Error, "error", "error"},
		{"no error", nil, codes.Unset, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
			span := scrubbingStarter(context.Background(), tp.Tracer("test"), "RunActivity:task")
			// What the contrib interceptor's Finish does.
			span.RecordError(tt.err)
			if tt.err != nil {
				span.SetStatus(codes.Error, tt.err.Error())
			}
			span.End()

			ended := rec.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			got := ended[0]
			if got.Status().Code != tt.wantCode || got.Status().Description != tt.wantDesc {
				t.Fatalf("status = %+v, want {%v %q}", got.Status(), tt.wantCode, tt.wantDesc)
			}
			events := got.Events()
			if tt.wantType == "" {
				if len(events) != 0 {
					t.Fatalf("events = %+v, want none", events)
				}
			} else {
				if len(events) != 1 || events[0].Name != "exception" {
					t.Fatalf("events = %+v, want one exception event", events)
				}
				attrs := map[string]string{}
				for _, a := range events[0].Attributes {
					attrs[string(a.Key)] = a.Value.String()
				}
				if attrs["exception.type"] != tt.wantType {
					t.Fatalf("exception.type = %q, want %q", attrs["exception.type"], tt.wantType)
				}
				for _, k := range []string{"exception.message", "exception.stacktrace"} {
					if _, ok := attrs[k]; ok {
						t.Fatalf("event has %s", k)
					}
				}
			}
			if s := fmt.Sprintf("%+v %+v %+v", got.Status(), got.Events(), got.Attributes()); strings.Contains(s, "synthetic") {
				t.Fatalf("span leaks error text: %s", s)
			}
		})
	}
}

// Baggage a caller sends would be stored in the run's history and sent to
// every worker; only the trace context may travel in Temporal headers.
func TestTemporalTracingCarriesNoBaggage(t *testing.T) {
	tp := sdktrace.NewTracerProvider()
	tr, err := temporalotel.NewTracer(tracerOptions(tp))
	if err != nil {
		t.Fatal(err)
	}
	m, err := baggage.NewMember("user.email", "someone%40example.com")
	if err != nil {
		t.Fatal(err)
	}
	b, err := baggage.New(m)
	if err != nil {
		t.Fatal(err)
	}
	ctx, span := tp.Tracer("test").Start(baggage.ContextWithBaggage(context.Background(), b), "rpc")
	defer span.End()

	header, err := tr.MarshalSpan(tr.SpanFromContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	if header["traceparent"] == "" {
		t.Fatalf("header = %v, want a traceparent", header)
	}
	for k, v := range header {
		if k != "traceparent" && k != "tracestate" {
			t.Fatalf("header carries %s=%q, want only the trace context", k, v)
		}
	}
}
