// Package telemetry sets up OpenTelemetry traces and Prometheus metrics, and
// provides the Connect interceptors that log and trace every RPC.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/server"
)

// TemporalMeterName is the meter Temporal's SDK reports its metrics on.
const TemporalMeterName = "temporal-sdk-go"

// temporalLatencyBuckets are for the SDK's latencies, in seconds: mostly
// milliseconds (polls, workflow tasks), up to a long activity.
var temporalLatencyBuckets = []float64{
	0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300, 900,
}

// temporalLatencyView gives the SDK's histograms those buckets; the
// default ones start at 5 s, so nearly every observation would land in the
// first bucket.
var temporalLatencyView = sdkmetric.NewView(
	sdkmetric.Instrument{Kind: sdkmetric.InstrumentKindHistogram, Scope: instrumentation.Scope{Name: TemporalMeterName}},
	sdkmetric.Stream{Aggregation: sdkmetric.AggregationExplicitBucketHistogram{Boundaries: temporalLatencyBuckets}},
)

// Telemetry holds the providers and the /metrics handler.
type Telemetry struct {
	// Metrics serves the Prometheus exposition format.
	Metrics http.Handler
	// TracesExported reports whether spans leave the process (OTLP set).
	TracesExported bool

	shutdown []func(context.Context) error
}

// Setup installs global tracer and meter providers. Spans are exported over
// OTLP only when OTEL_EXPORTER_OTLP_ENDPOINT (or the traces variant) is set,
// so nothing leaves the host by default. Metrics are always served locally.
func Setup(ctx context.Context, service string) (*Telemetry, error) {
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(semconv.ServiceName(service)))
	if err != nil {
		return nil, fmt.Errorf("build resource: %w", err)
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	exp, err := otelprom.New(otelprom.WithRegisterer(reg))
	if err != nil {
		return nil, fmt.Errorf("create prometheus exporter: %w", err)
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exp), sdkmetric.WithResource(res),
		sdkmetric.WithView(temporalLatencyView))
	otel.SetMeterProvider(mp)

	t := &Telemetry{
		Metrics:  promhttp.HandlerFor(reg, promhttp.HandlerOpts{}),
		shutdown: []func(context.Context) error{mp.Shutdown},
	}

	tpOpts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" {
		te, err := otlptracegrpc.New(ctx)
		if err != nil {
			return nil, fmt.Errorf("create otlp exporter: %w", err)
		}
		tpOpts = append(tpOpts, sdktrace.WithBatcher(te))
		t.TracesExported = true
	}
	tp := sdktrace.NewTracerProvider(tpOpts...)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.shutdown = append(t.shutdown, tp.Shutdown)
	return t, nil
}

// ServeMetrics serves /metrics, and nothing else, on its own listener
// (port, or defaultPort when empty) until ctx is done or stop is called.
// It returns the listening address and stop, which stops the server and
// waits for it.
func (t *Telemetry) ServeMetrics(ctx context.Context, logger *slog.Logger, port, defaultPort string) (addr string, stop func(), err error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", server.Addr(port, defaultPort))
	if err != nil {
		return "", nil, fmt.Errorf("listen for metrics: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	mux := http.NewServeMux()
	mux.Handle("/metrics", t.Metrics)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Run(ctx, logger.With("listener", "metrics"), ln, mux); err != nil {
			logger.Error("metrics server stopped", "error", err)
		}
	}()
	return ln.Addr().String(), func() { cancel(); <-done }, nil
}

// Shutdown flushes and stops the providers.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var errs []error
	for _, f := range t.shutdown {
		if err := f(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("shutdown telemetry: %w", err)
	}
	return nil
}
