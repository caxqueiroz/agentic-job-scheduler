package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.temporal.io/sdk/client"
	temporalotel "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/telemetry"
)

// ServiceConfig is the orchestrator's runtime configuration, read from the
// environment.
type ServiceConfig struct {
	DatabaseURL       string // DATABASE_URL (required)
	TemporalAddress   string // TEMPORAL_ADDRESS, default localhost:7233
	TemporalNamespace string // TEMPORAL_NAMESPACE, default "default"
	TaskQueue         string // TEMPORAL_TASK_QUEUE, default ajs-orchestrator
	MetricsPort       string // METRICS_PORT, default 9091
	Activities        Config // AJS_TASK_QUEUE_OVERRIDE, AJS_RUN_TIMEOUT, AJS_TASK_START_TO_CLOSE
}

// ServiceConfigFromEnv reads ServiceConfig from environment variables.
func ServiceConfigFromEnv() (ServiceConfig, error) {
	c := ServiceConfig{
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		TemporalAddress:   envOr("TEMPORAL_ADDRESS", "localhost:7233"),
		TemporalNamespace: envOr("TEMPORAL_NAMESPACE", "default"),
		TaskQueue:         envOr("TEMPORAL_TASK_QUEUE", runs.DefaultTaskQueue),
		MetricsPort:       envOr("METRICS_PORT", "9091"),
		Activities:        Config{TaskQueueOverride: os.Getenv("AJS_TASK_QUEUE_OVERRIDE")},
	}
	if c.DatabaseURL == "" {
		return ServiceConfig{}, errors.New("DATABASE_URL is not set")
	}
	var err error
	if c.Activities.DefaultRunTimeout, err = envDuration("AJS_RUN_TIMEOUT", 0); err != nil {
		return ServiceConfig{}, err
	}
	if c.Activities.DefaultStartToClose, err = envDuration("AJS_TASK_START_TO_CLOSE", defaultStartToClose); err != nil {
		return ServiceConfig{}, err
	}
	if c.Activities.DefaultStartToClose <= 0 {
		return ServiceConfig{}, errors.New("AJS_TASK_START_TO_CLOSE must be positive")
	}
	return c, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid %s %q", key, v)
	}
	return d, nil
}

// Setup starts the orchestrator for app.Service: a database pool, a
// Temporal client and a worker running RunJob on the orchestrator's task
// queue, with telemetry and tracing. Temporal may not be ready when the orchestrator starts (the local
// stack creates its namespace after the server is up), so the worker is
// started in the background and retried with backoff instead of failing the
// process; /healthz is served meanwhile. The returned cleanup waits for that
// and stops the worker and closes the client and the pool.
func Setup(ctx context.Context, _ *http.ServeMux, logger *slog.Logger) (func(), error) {
	cfg, err := ServiceConfigFromEnv()
	if err != nil {
		return nil, err
	}
	tel, err := telemetry.Setup(ctx, "ajs-orchestrator")
	if err != nil {
		return nil, err
	}
	shutdownTelemetry := func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := tel.Shutdown(shutdownCtx); err != nil {
			logger.Warn("telemetry shutdown failed", "error", err)
		}
	}
	tr, err := telemetry.NewTemporalTracing(otel.GetTracerProvider())
	if err != nil {
		shutdownTelemetry()
		return nil, err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		shutdownTelemetry()
		return nil, fmt.Errorf("open database pool: %w", err)
	}
	metricsAddr, stopMetrics, err := tel.ServeMetrics(ctx, logger, cfg.MetricsPort, "9091")
	if err != nil {
		pool.Close()
		shutdownTelemetry()
		return nil, err
	}
	td := telemetryDeps{
		interceptors: []interceptor.ClientInterceptor{tr},
		metrics: temporalotel.NewMetricsHandler(temporalotel.MetricsHandlerOptions{
			OnError: func(err error) { logger.Warn("temporal metric failed", "error", err) },
		}),
		tracesExported: tel.TracesExported,
		metricsAddr:    metricsAddr,
	}
	metrics, err := NewMetrics(otel.Meter(MeterName))
	if err != nil {
		pool.Close()
		shutdownTelemetry()
		return nil, err
	}
	q := db.New(pool)
	acts := &Activities{Load: q, Index: q, Scheduled: q, Config: cfg.Activities, Metrics: metrics}

	var (
		tc client.Client
		w  worker.Worker
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tc, w = startWorker(ctx, cfg, acts, logger, td)
	}()
	return func() {
		<-done
		if w != nil {
			w.Stop()
		}
		if tc != nil {
			tc.Close()
		}
		pool.Close()
		stopMetrics()
		shutdownTelemetry()
	}, nil
}

// telemetryDeps is what the worker's Temporal client needs for traces and
// metrics, and what the ready log reports.
type telemetryDeps struct {
	interceptors   []interceptor.ClientInterceptor
	metrics        client.MetricsHandler
	tracesExported bool
	metricsAddr    string
}

// Backoff between attempts to reach Temporal.
const (
	startRetryInitial = time.Second
	startRetryMax     = 30 * time.Second
)

// startWorker connects to Temporal and starts the worker, retrying until it
// succeeds or ctx is done (then it returns nils).
func startWorker(ctx context.Context, cfg ServiceConfig, acts *Activities, logger *slog.Logger, td telemetryDeps) (client.Client, worker.Worker) {
	wait := startRetryInitial
	for {
		tc, w, err := tryStartWorker(ctx, cfg, acts, logger, td)
		if err == nil {
			logger.Info("orchestrator ready", "temporal_address", cfg.TemporalAddress, "task_queue", cfg.TaskQueue,
				"run_timeout", cfg.Activities.DefaultRunTimeout.String(),
				"task_queue_override", cfg.Activities.TaskQueueOverride, "traces_exported", td.tracesExported,
				"metrics_addr", td.metricsAddr)
			return tc, w
		}
		logger.Warn("temporal not ready, retrying", "temporal_address", cfg.TemporalAddress,
			"error", err, "retry_in", wait.String())
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, nil
		case <-t.C:
		}
		wait = min(2*wait, startRetryMax)
	}
}

func tryStartWorker(ctx context.Context, cfg ServiceConfig, acts *Activities, logger *slog.Logger, td telemetryDeps) (client.Client, worker.Worker, error) {
	// Interceptors on the client also apply to its workers.
	tc, err := client.DialContext(ctx, client.Options{
		HostPort:       cfg.TemporalAddress,
		Namespace:      cfg.TemporalNamespace,
		Logger:         temporallog.NewStructuredLogger(logger.With("component", "temporal")),
		Interceptors:   td.interceptors,
		MetricsHandler: td.metrics,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("connect to temporal: %w", err)
	}
	w := worker.New(tc, cfg.TaskQueue, worker.Options{})
	Register(w, acts)
	if err := w.Start(); err != nil {
		tc.Close()
		return nil, nil, fmt.Errorf("start worker: %w", err)
	}
	return tc, w, nil
}
