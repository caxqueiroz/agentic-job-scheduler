package orchestrator

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/server"
)

func TestServiceConfigFromEnv(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want ServiceConfig
		err  string
	}{
		{name: "missing database", env: map[string]string{}, err: "DATABASE_URL"},
		{
			name: "defaults",
			env:  map[string]string{"DATABASE_URL": "postgres://x"},
			want: ServiceConfig{
				DatabaseURL: "postgres://x", TemporalAddress: "localhost:7233", TemporalNamespace: "default",
				TaskQueue: runs.DefaultTaskQueue, MetricsPort: "9091", Activities: Config{DefaultStartToClose: 10 * time.Minute},
			},
		},
		{
			name: "everything set",
			env: map[string]string{
				"DATABASE_URL": "postgres://x", "TEMPORAL_ADDRESS": "t:7233", "TEMPORAL_NAMESPACE": "ns",
				"TEMPORAL_TASK_QUEUE": "q", "AJS_TASK_QUEUE_OVERRIDE": "dev", "AJS_RUN_TIMEOUT": "1h",
				"AJS_TASK_START_TO_CLOSE": "5m", "METRICS_PORT": "9999",
			},
			want: ServiceConfig{
				DatabaseURL: "postgres://x", TemporalAddress: "t:7233", TemporalNamespace: "ns", TaskQueue: "q", MetricsPort: "9999",
				Activities: Config{TaskQueueOverride: "dev", DefaultRunTimeout: time.Hour, DefaultStartToClose: 5 * time.Minute},
			},
		},
		{name: "bad run timeout", env: map[string]string{"DATABASE_URL": "x", "AJS_RUN_TIMEOUT": "soon"}, err: "AJS_RUN_TIMEOUT"},
		{name: "zero start to close", env: map[string]string{"DATABASE_URL": "x", "AJS_TASK_START_TO_CLOSE": "0s"}, err: "must be positive"},
	}
	keys := []string{
		"DATABASE_URL", "TEMPORAL_ADDRESS", "TEMPORAL_NAMESPACE", "TEMPORAL_TASK_QUEUE",
		"AJS_TASK_QUEUE_OVERRIDE", "AJS_RUN_TIMEOUT", "AJS_TASK_START_TO_CLOSE", "METRICS_PORT",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range keys {
				t.Setenv(k, tc.env[k])
			}
			got, err := ServiceConfigFromEnv()
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// TestSetupRunsJobs starts the production wiring (Setup) against Postgres
// and the Temporal dev server and runs a job through runs.Service. Only the
// job's Python worker is faked.
func TestSetupRunsJobs(t *testing.T) {
	c := temporalClient(t)
	s := spec("setup-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{pyTask("a")})
	p := newPG(t, s)
	queue := "orch-setup-" + uuid.NewString()
	t.Setenv("DATABASE_URL", p.pool.Config().ConnString())
	t.Setenv("TEMPORAL_ADDRESS", devServer.FrontendHostPort())
	t.Setenv("TEMPORAL_NAMESPACE", "default")
	t.Setenv("TEMPORAL_TASK_QUEUE", queue)
	t.Setenv("AJS_TASK_QUEUE_OVERRIDE", "")
	t.Setenv("AJS_RUN_TIMEOUT", "")
	t.Setenv("AJS_TASK_START_TO_CLOSE", "")
	// No OTLP endpoint: spans stay in the process.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("METRICS_PORT", "0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs lockedBuffer
	cleanup, err := Setup(ctx, server.NewMux(), slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer cleanup()
	startJobWorker(t, c, s, p.ns.String(), nil)

	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	runID := p.newRun(t, map[string]any{})
	if err := svc.Launch(ctx, p.ns, runID, p.version); err != nil {
		t.Fatal(err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, time.Minute)
	defer waitCancel()
	var res RunResult
	if err := c.GetWorkflow(waitCtx, runs.WorkflowID(runID), "").Get(waitCtx, &res); err != nil {
		t.Fatal(err)
	}
	if r := p.run(t, runID); r.Status != runs.StatusSucceeded {
		t.Fatalf("run status %s", r.Status)
	}
	if out := logs.String(); !strings.Contains(out, `msg="orchestrator ready"`) || !strings.Contains(out, "traces_exported=false") {
		t.Fatalf("ready log does not say traces stay local:\n%s", out)
	}
	body := getMetrics(t, logs.String())
	if !strings.Contains(body, "temporal_") {
		t.Fatalf("/metrics lacks Temporal worker metrics; types: %v", metricTypes(body))
	}
	// The run's metrics, under their Prometheus names.
	for _, want := range []string{`ajs_runs_finished_total{`, `status="succeeded"`, `trigger="api"`, "ajs_run_duration_seconds_bucket{", "ajs_task_attempts_total{"} {
		if !strings.Contains(body, want) {
			t.Fatalf("/metrics lacks %s; types: %v", want, metricTypes(body))
		}
	}
}

// getMetrics reads /metrics from the address the ready log names.
func getMetrics(t *testing.T, logs string) string {
	t.Helper()
	m := regexp.MustCompile(`metrics_addr=(\S+)`).FindStringSubmatch(logs)
	if m == nil {
		t.Fatalf("no metrics_addr logged:\n%s", logs)
	}
	resp, err := http.Get("http://" + loopback(t, m[1]) + "/metrics") //nolint:noctx // test
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d, %v", resp.StatusCode, err)
	}
	return string(data)
}

// loopback is the loopback address of a listener on every interface
// ("[::]:port" or "0.0.0.0:port"), in the listener's family. Dialling "[::]"
// itself can reach another process on macOS (Docker's port proxy may hold
// the same port on 127.0.0.1).
func loopback(t *testing.T, addr string) string {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("address %q: %v", addr, err)
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort("::1", port)
}

// metricTypes lists the non-runtime metric families in a /metrics body.
func metricTypes(body string) []string {
	var names []string
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "# TYPE") && !strings.Contains(line, " go_") && !strings.Contains(line, " process_") {
			names = append(names, line)
		}
	}
	return names
}

// lockedBuffer is a bytes.Buffer safe for the worker goroutine and the test.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Temporal may start after the orchestrator. Setup must not fail (the
// process would restart, and with Docker-assigned ports get a new host
// port); it retries in the background, and cleanup still returns promptly.
func TestSetupWaitsForTemporal(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://ajs@127.0.0.1:1/ajs?sslmode=disable") // never dialled
	t.Setenv("TEMPORAL_ADDRESS", "127.0.0.1:1")
	t.Setenv("METRICS_PORT", "0")
	t.Setenv("AJS_RUN_TIMEOUT", "")
	t.Setenv("AJS_TASK_START_TO_CLOSE", "")
	ctx, cancel := context.WithCancel(context.Background())
	cleanup, err := Setup(ctx, server.NewMux(), slog.New(slog.DiscardHandler))
	if err != nil {
		cancel()
		t.Fatalf("Setup must not fail while Temporal is unreachable: %v", err)
	}
	time.Sleep(100 * time.Millisecond) // let the first attempt fail
	cancel()
	done := make(chan struct{})
	go func() { cleanup(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("cleanup did not return after the context was cancelled")
	}
}

func TestSetupNeedsADatabase(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	if _, err := Setup(context.Background(), server.NewMux(), slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("want an error without DATABASE_URL")
	}
}
