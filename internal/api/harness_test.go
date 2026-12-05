package api_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

func TestMain(m *testing.M) {
	code := testdb.Run(m)
	testtemporal.Stop()
	os.Exit(code)
}

// fakeLauncher accepts every start and remembers workflows, like a healthy
// Temporal with no worker.
type fakeLauncher struct {
	mu        sync.Mutex
	workflows map[string]bool
	cancels   []string
	startErr  error
	signals   []runs.ApprovalSignal
	events    []sentEvent
	eventErr  error
	signalErr error
	// snapshots answer ReuseSnapshot by workflow ID; snapErr fails it.
	snapshots map[string]runs.ReuseSnapshot
	snapErr   error
}

// ReuseSnapshot stands in for the Temporal query of a run's state.
func (f *fakeLauncher) ReuseSnapshot(_ context.Context, workflowID, _ string) (runs.ReuseSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.snapErr != nil {
		return runs.ReuseSnapshot{}, f.snapErr
	}
	s, ok := f.snapshots[workflowID]
	if !ok {
		return runs.ReuseSnapshot{}, runs.ErrSnapshotUnavailable
	}
	return s, nil
}

func (f *fakeLauncher) setSnapshot(workflowID string, s runs.ReuseSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.snapshots == nil {
		f.snapshots = map[string]runs.ReuseSnapshot{}
	}
	f.snapshots[workflowID] = s
}

func (f *fakeLauncher) Signal(_ context.Context, _ string, sig runs.ApprovalSignal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.signalErr != nil {
		return f.signalErr
	}
	f.signals = append(f.signals, sig)
	return nil
}

// sentEvent is an event signal the fake received.
type sentEvent struct {
	WorkflowID string
	Signal     runs.EventSignal
}

func (f *fakeLauncher) SignalEvent(_ context.Context, workflowID string, sig runs.EventSignal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.eventErr != nil {
		return f.eventErr
	}
	f.events = append(f.events, sentEvent{WorkflowID: workflowID, Signal: sig})
	return nil
}

func (f *fakeLauncher) sentEvents() []sentEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentEvent(nil), f.events...)
}

func (f *fakeLauncher) sent() []runs.ApprovalSignal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runs.ApprovalSignal(nil), f.signals...)
}

func (f *fakeLauncher) Start(_ context.Context, p runs.StartParams) (runs.StartResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return runs.StartResult{}, f.startErr
	}
	f.workflows[p.WorkflowID] = true
	return runs.StartResult{TemporalRunID: "t-" + p.RunID.String()}, nil
}

func (f *fakeLauncher) Describe(_ context.Context, id string) (runs.WorkflowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.workflows[id] {
		return runs.WorkflowInfo{}, runs.ErrNotFound
	}
	return runs.WorkflowInfo{TemporalRunID: "t", Running: true}, nil
}

func (f *fakeLauncher) Cancel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	return nil
}

// syncBuffer collects log output from the server goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type harness struct {
	t        *testing.T
	srv      *httptest.Server
	pool     *pgxpool.Pool
	q        *db.Queries
	launcher *fakeLauncher
	logs     *syncBuffer
}

func newHarness(t *testing.T, opts ...func(*api.Deps)) *harness {
	t.Helper()
	return newHarnessWith(t, nil, opts...)
}

// newHarnessWith is newHarness with schedules applied by sched.
func newHarnessWith(t *testing.T, sched schedules.Scheduler, opts ...func(*api.Deps)) *harness {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	f := &fakeLauncher{workflows: map[string]bool{}}
	svc := runs.NewService(db.New(pool), f, logger, runs.Config{})
	mux := http.NewServeMux()
	deps := api.Deps{Pool: pool, Runs: svc, Logger: logger}
	if sched != nil {
		deps.Schedules = schedules.NewSyncer(pool, sched, logger, schedules.Config{})
	}
	for _, o := range opts {
		o(&deps)
	}
	if err := api.Register(mux, deps); err != nil {
		t.Fatalf("Register: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &harness{t: t, srv: srv, pool: pool, q: db.New(pool), launcher: f, logs: logs}
}

// token mints a token in namespace ns (created if needed).
func (h *harness) token(ns string, scopes ...auth.Scope) string {
	h.t.Helper()
	_, secret, err := tokens.Bootstrap(context.Background(), h.pool, ns, "test", scopes)
	if err != nil {
		h.t.Fatalf("bootstrap token: %v", err)
	}
	return secret
}

type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if b != "" {
			req.Header().Set("Authorization", "Bearer "+string(b))
		}
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

type clients struct {
	access        ajsv1connect.AccessServiceClient
	auth          ajsv1connect.AuthServiceClient
	calendars     ajsv1connect.CalendarServiceClient
	health        ajsv1connect.HealthServiceClient
	insights      ajsv1connect.InsightsServiceClient
	jobs          ajsv1connect.JobServiceClient
	notifications ajsv1connect.NotificationServiceClient
	runs          ajsv1connect.RunServiceClient
	tokens        ajsv1connect.TokenServiceClient
	schedules     ajsv1connect.ScheduleServiceClient
	webhooks      ajsv1connect.WebhookServiceClient
	worker        ajsv1connect.WorkerServiceClient
}

func (h *harness) clients(token string, opts ...connect.ClientOption) clients {
	opts = append(opts, connect.WithInterceptors(bearer(token)))
	c, u := h.srv.Client(), h.srv.URL
	return clients{
		access:        ajsv1connect.NewAccessServiceClient(c, u, opts...),
		auth:          ajsv1connect.NewAuthServiceClient(c, u, opts...),
		calendars:     ajsv1connect.NewCalendarServiceClient(c, u, opts...),
		health:        ajsv1connect.NewHealthServiceClient(c, u, opts...),
		insights:      ajsv1connect.NewInsightsServiceClient(c, u, opts...),
		jobs:          ajsv1connect.NewJobServiceClient(c, u, opts...),
		notifications: ajsv1connect.NewNotificationServiceClient(c, u, opts...),
		runs:          ajsv1connect.NewRunServiceClient(c, u, opts...),
		tokens:        ajsv1connect.NewTokenServiceClient(c, u, opts...),
		schedules:     ajsv1connect.NewScheduleServiceClient(c, u, opts...),
		webhooks:      ajsv1connect.NewWebhookServiceClient(c, u, opts...),
		worker:        ajsv1connect.NewWorkerServiceClient(c, u, opts...),
	}
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatalf("struct: %v", err)
	}
	return s
}

// spec is a job spec with an input schema requiring a string "topic".
func spec(t *testing.T) *structpb.Struct {
	t.Helper()
	return mustStruct(t, map[string]any{
		"tasks": []any{map[string]any{"id": "fetch"}},
		"input_schema": map[string]any{
			"type":       "object",
			"properties": map[string]any{"topic": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}},
			"required":   []any{"topic"},
		},
	})
}

func (h *harness) deploy(c clients, job string) *ajsv1.JobVersion {
	h.t.Helper()
	resp, err := c.jobs.DeployJobVersion(context.Background(), connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: job, Spec: spec(h.t), CodeRef: "registry.example/jobs:1",
	}))
	if err != nil {
		h.t.Fatalf("deploy %s: %v", job, err)
	}
	return resp.Msg.GetVersion()
}

func (h *harness) start(c clients, job string, inputs map[string]any) *ajsv1.Run {
	h.t.Helper()
	resp, err := c.runs.StartRun(context.Background(), connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: job, Inputs: mustStruct(h.t, inputs),
	}))
	if err != nil {
		h.t.Fatalf("start %s: %v", job, err)
	}
	return resp.Msg.GetRun()
}

func wantCode(t *testing.T, err error, code connect.Code) {
	t.Helper()
	if got := connect.CodeOf(err); err == nil || got != code {
		t.Fatalf("err = %v (code %v), want code %v", err, got, code)
	}
}
