package api_test

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/heartbeat"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

const orchQueue = "orch-test"

// fakeTemporal answers Check and Pollers from fixed values.
type fakeTemporal struct {
	mu       sync.Mutex
	checkErr error
	pollers  map[string]int
	calls    int
}

func (f *fakeTemporal) Check(context.Context) error { return f.checkErr }

func (f *fakeTemporal) Pollers(_ context.Context, queue string, _ api.PollerKind) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.pollers[queue], nil
}

func withTemporal(f *fakeTemporal) func(*api.Deps) {
	return func(d *api.Deps) {
		d.Temporal = f
		d.OrchestratorTaskQueue = orchQueue
	}
}

func getHealth(t *testing.T, _ *harness, c clients) *ajsv1.GetSystemHealthResponse {
	t.Helper()
	resp, err := c.insights.GetSystemHealth(context.Background(), connect.NewRequest(&ajsv1.GetSystemHealthRequest{}))
	if err != nil {
		t.Fatalf("GetSystemHealth: %v", err)
	}
	return resp.Msg
}

func component(t *testing.T, r *ajsv1.GetSystemHealthResponse, name string) *ajsv1.ComponentHealth {
	t.Helper()
	for _, c := range r.GetComponents() {
		if c.GetComponent() == name {
			return c
		}
	}
	t.Fatalf("component %q missing from %v", name, r.GetComponents())
	return nil
}

// beat inserts a heartbeat of the given age.
func (h *harness) beat(component string, age, interval time.Duration) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		"INSERT INTO component_heartbeats (component, replica_id, interval_ms, last_ok_at) VALUES ($1, gen_random_uuid(), $2, now() - make_interval(secs => $3))",
		component, interval.Milliseconds(), age.Seconds()); err != nil {
		h.t.Fatalf("insert heartbeat: %v", err)
	}
}

func TestHealthAllGood(t *testing.T) {
	ft := &fakeTemporal{pollers: map[string]int{orchQueue: 2}}
	h := newHarness(t, withTemporal(ft))
	h.beat(heartbeat.RunReconciler, time.Second, 30*time.Second)
	h.beat(heartbeat.ScheduleReconciler, time.Second, 30*time.Second)
	h.beat(heartbeat.SlackSender, time.Second, 30*time.Second)
	c := h.clients(h.token("team-a", auth.ScopeRead))

	wantOrder := []string{"api", "postgres", "temporal", "orchestrator", "run_reconciler", "schedule_reconciler", "slack_sender"}
	r := getHealth(t, h, c)
	var got []string
	for _, cc := range r.GetComponents() {
		got = append(got, cc.GetComponent())
	}
	if !slices.Equal(got, wantOrder) {
		t.Fatalf("components = %v, want %v", got, wantOrder)
	}
	for _, name := range wantOrder {
		want := ajsv1.HealthState_HEALTH_STATE_OK
		if name == "slack_sender" {
			want = ajsv1.HealthState_HEALTH_STATE_OFF // no AJS_SECRET_KEY
		}
		if s := component(t, r, name).GetState(); s != want {
			t.Errorf("%s = %v, want %v", name, s, want)
		}
	}
	if d := component(t, r, "orchestrator").GetDetail(); d != "2 pollers" {
		t.Errorf("orchestrator detail = %q", d)
	}
	if d := component(t, r, "slack_sender").GetDetail(); d != "AJS_SECRET_KEY not set" {
		t.Errorf("slack detail = %q", d)
	}
	if r.GetApiVersion() == "" || r.GetCheckedAt() == nil {
		t.Errorf("api_version %q, checked_at %v", r.GetApiVersion(), r.GetCheckedAt())
	}
	if s := r.GetWorkers().GetState(); s != ajsv1.HealthState_HEALTH_STATE_OK {
		t.Errorf("workers with no active jobs = %v, want OK", s)
	}

	t.Run("with a secret key", func(t *testing.T) {
		box, err := secretbox.ParseKey(base64.StdEncoding.EncodeToString(make([]byte, 32)))
		if err != nil {
			t.Fatal(err)
		}
		h := newHarness(t, withTemporal(ft), func(d *api.Deps) { d.SecretKey = box })
		h.beat(heartbeat.SlackSender, time.Second, 30*time.Second)
		r := getHealth(t, h, h.clients(h.token("team-a", auth.ScopeRead)))
		if s := component(t, r, "slack_sender").GetState(); s != ajsv1.HealthState_HEALTH_STATE_OK {
			t.Errorf("slack_sender = %v, want OK", s)
		}
	})
}

func TestHealthTemporalDown(t *testing.T) {
	h := newHarness(t, withTemporal(&fakeTemporal{checkErr: errors.New("connection refused to 10.0.0.1:7233")}))
	r := getHealth(t, h, h.clients(h.token("team-a", auth.ScopeRead)))
	for name, want := range map[string]ajsv1.HealthState{
		"temporal":     ajsv1.HealthState_HEALTH_STATE_DOWN,
		"orchestrator": ajsv1.HealthState_HEALTH_STATE_UNKNOWN,
		"postgres":     ajsv1.HealthState_HEALTH_STATE_OK,
	} {
		if s := component(t, r, name).GetState(); s != want {
			t.Errorf("%s = %v, want %v", name, s, want)
		}
	}
	if d := component(t, r, "temporal").GetDetail(); d != "unreachable" {
		t.Errorf("temporal detail %q leaks the error", d)
	}
	if s := r.GetWorkers().GetState(); s != ajsv1.HealthState_HEALTH_STATE_UNKNOWN {
		t.Errorf("workers = %v, want UNKNOWN", s)
	}
}

func TestHealthTemporalNotConfigured(t *testing.T) {
	h := newHarness(t)
	r := getHealth(t, h, h.clients(h.token("team-a", auth.ScopeRead)))
	c := component(t, r, "temporal")
	if c.GetState() != ajsv1.HealthState_HEALTH_STATE_UNKNOWN || c.GetDetail() != "not configured" {
		t.Errorf("temporal = %v %q", c.GetState(), c.GetDetail())
	}
}

func TestHealthOrchestratorWithoutPollers(t *testing.T) {
	h := newHarness(t, withTemporal(&fakeTemporal{}))
	r := getHealth(t, h, h.clients(h.token("team-a", auth.ScopeRead)))
	if s := component(t, r, "orchestrator").GetState(); s != ajsv1.HealthState_HEALTH_STATE_DOWN {
		t.Errorf("orchestrator = %v, want DOWN", s)
	}
}

func TestHealthHeartbeatThresholds(t *testing.T) {
	h := newHarness(t, withTemporal(&fakeTemporal{pollers: map[string]int{orchQueue: 1}}))
	h.beat(heartbeat.RunReconciler, 100*time.Second, 30*time.Second)
	h.beat(heartbeat.ScheduleReconciler, 400*time.Second, 30*time.Second)
	r := getHealth(t, h, h.clients(h.token("team-a", auth.ScopeRead)))
	for name, want := range map[string]ajsv1.HealthState{
		"run_reconciler":      ajsv1.HealthState_HEALTH_STATE_DEGRADED,
		"schedule_reconciler": ajsv1.HealthState_HEALTH_STATE_DOWN,
	} {
		c := component(t, r, name)
		if c.GetState() != want {
			t.Errorf("%s = %v, want %v", name, c.GetState(), want)
		}
		if c.GetLastOkAt() == nil || c.GetDetail() == "" {
			t.Errorf("%s has no last_ok_at or detail: %v", name, c)
		}
	}
	// Slack is off here, and a loop with no row is unknown.
	h2 := newHarness(t, withTemporal(&fakeTemporal{}))
	r = getHealth(t, h2, h2.clients(h2.token("team-a", auth.ScopeRead)))
	c := component(t, r, "run_reconciler")
	if c.GetState() != ajsv1.HealthState_HEALTH_STATE_UNKNOWN || c.GetDetail() != "no pass yet" {
		t.Errorf("run_reconciler without a row = %v %q", c.GetState(), c.GetDetail())
	}
}

func queueOf(h *harness, ns, job string) string {
	return orchestrator.TaskQueueFor(h.namespaceUUID(ns).String(), job)
}

func TestWorkerHealthCountsOnlyActiveJobs(t *testing.T) {
	ft := &fakeTemporal{pollers: map[string]int{}}
	m := &memScheduler{schedules: map[string]schedules.Wanted{}}
	h := newHarnessWith(t, m, withTemporal(ft))
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	plain := scheduledSpec(t, nil)
	every10 := scheduledSpec(t, map[string]any{"cron": "*/10 * * * *"})

	mustDeploy(t, c, "idle", plain)
	mustDeploy(t, c, "busy", plain)
	mustDeploy(t, c, "soon", every10)
	mustDeploy(t, c, "paused", every10)
	if _, err := c.schedules.PauseSchedule(context.Background(), connect.NewRequest(&ajsv1.PauseScheduleRequest{JobName: "paused"})); err != nil {
		t.Fatalf("pause: %v", err)
	}
	h.start(c, "busy", nil)
	ft.pollers[queueOf(h, "team-a", "soon")] = 1

	w := getHealth(t, h, c).GetWorkers()
	if w.GetActiveJobs() != 2 || w.GetActiveJobsWithWorkers() != 1 {
		t.Errorf("active %d, with workers %d; want 2 and 1", w.GetActiveJobs(), w.GetActiveJobsWithWorkers())
	}
	if !slices.Equal(w.GetJobsWithoutWorkers(), []string{"busy"}) {
		t.Errorf("jobs_without_workers = %v, want [busy]", w.GetJobsWithoutWorkers())
	}
	if w.GetState() != ajsv1.HealthState_HEALTH_STATE_DEGRADED {
		t.Errorf("state = %v, want DEGRADED", w.GetState())
	}

	// With no workers anywhere it is DOWN; with workers for both, OK.
	ft.mu.Lock()
	ft.pollers = map[string]int{}
	ft.mu.Unlock()
	if s := getHealth(t, h, c).GetWorkers().GetState(); s != ajsv1.HealthState_HEALTH_STATE_DOWN {
		t.Errorf("no workers: state = %v, want DOWN", s)
	}
	ft.mu.Lock()
	ft.pollers[queueOf(h, "team-a", "soon")] = 1
	ft.pollers[queueOf(h, "team-a", "busy")] = 3
	ft.mu.Unlock()
	if s := getHealth(t, h, c).GetWorkers().GetState(); s != ajsv1.HealthState_HEALTH_STATE_OK {
		t.Errorf("all have workers: state = %v, want OK", s)
	}
}

func TestWorkerHealthNamespaceScoped(t *testing.T) {
	ft := &fakeTemporal{pollers: map[string]int{}}
	h := newHarness(t, withTemporal(ft))
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(other, "theirs")
	h.start(other, "theirs", map[string]any{"topic": "t"})
	mine := h.clients(h.token("team-a", auth.ScopeRead))

	w := getHealth(t, h, mine).GetWorkers()
	if w.GetActiveJobs() != 0 || len(w.GetJobsWithoutWorkers()) != 0 || w.GetState() != ajsv1.HealthState_HEALTH_STATE_OK {
		t.Errorf("another namespace's run leaks in: %v", w)
	}
}

func TestWorkerHealthTaskQueueOverride(t *testing.T) {
	ft := &fakeTemporal{pollers: map[string]int{"shared": 1}}
	h := newHarness(t, withTemporal(ft), func(d *api.Deps) { d.TaskQueueOverride = "shared" })
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "busy")
	h.start(c, "busy", map[string]any{"topic": "t"})
	w := getHealth(t, h, c).GetWorkers()
	if w.GetActiveJobsWithWorkers() != 1 || w.GetState() != ajsv1.HealthState_HEALTH_STATE_OK {
		t.Errorf("override queue ignored: %v", w)
	}
}

// fakeClient is a Temporal client that counts DescribeTaskQueue calls.
type fakeClient struct {
	client.Client
	describes int
	healthErr error
}

func (f *fakeClient) CheckHealth(context.Context, *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
	return &client.CheckHealthResponse{}, f.healthErr
}

func (f *fakeClient) DescribeTaskQueue(context.Context, string, enumspb.TaskQueueType) (*workflowservice.DescribeTaskQueueResponse, error) {
	f.describes++
	return &workflowservice.DescribeTaskQueueResponse{Pollers: []*taskqueue.PollerInfo{{}, {}}}, nil
}

func TestTemporalHealthCachesPollers(t *testing.T) {
	fc := &fakeClient{}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	th := api.NewTemporalHealth(fc, func() time.Time { return now })
	ctx := context.Background()

	for _, at := range []time.Duration{0, 29 * time.Second} {
		now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Add(at)
		n, err := th.Pollers(ctx, "q", api.ActivityPollers)
		if err != nil || n != 2 {
			t.Fatalf("Pollers = %d, %v", n, err)
		}
	}
	if fc.describes != 1 {
		t.Fatalf("describes after two calls within 29 s = %d, want 1", fc.describes)
	}
	// Another kind or queue is its own cache entry.
	if _, err := th.Pollers(ctx, "q", api.WorkflowPollers); err != nil {
		t.Fatal(err)
	}
	if fc.describes != 2 {
		t.Fatalf("describes for another kind = %d, want 2", fc.describes)
	}
	now = time.Date(2026, 1, 1, 12, 0, 31, 0, time.UTC)
	if _, err := th.Pollers(ctx, "q", api.ActivityPollers); err != nil {
		t.Fatal(err)
	}
	if fc.describes != 3 {
		t.Fatalf("describes after 31 s = %d, want 3", fc.describes)
	}

	// Check is never cached.
	fc.healthErr = errors.New("down")
	if err := th.Check(ctx); err == nil {
		t.Error("Check did not report the failure")
	}
}
