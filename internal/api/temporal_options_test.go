package api

import (
	"log/slog"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// The API's Temporal client carries the tracing interceptor, so workflows
// it starts join the RPC's trace.
func TestTemporalClientOptions(t *testing.T) {
	cfg := Config{TemporalAddress: "127.0.0.1:7233", TemporalNamespace: "ns"}
	opts, err := temporalClientOptions(cfg, slog.New(slog.DiscardHandler), sdktrace.NewTracerProvider())
	if err != nil {
		t.Fatal(err)
	}
	if opts.HostPort != cfg.TemporalAddress || opts.Namespace != cfg.TemporalNamespace {
		t.Fatalf("options = %s/%s, want %s/%s", opts.HostPort, opts.Namespace, cfg.TemporalAddress, cfg.TemporalNamespace)
	}
	if len(opts.Interceptors) != 1 || opts.Interceptors[0] == nil {
		t.Fatalf("interceptors = %v, want the tracing interceptor", opts.Interceptors)
	}
}
