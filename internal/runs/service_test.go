package runs_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// fakeLauncher simulates Temporal. Workflows holds what Temporal "knows".
type fakeLauncher struct {
	mu        sync.Mutex
	workflows map[string]runs.WorkflowInfo
	starts    []string
	cancels   []string
	// startErr is returned by Start; acceptOnErr makes Start record the
	// workflow even when it returns startErr (accepted but timed out).
	startErr    error
	acceptOnErr bool
	describeErr error
	cancelErr   error
	// beforeStart runs inside Start (to simulate races).
	beforeStart func()
}

func newFake() *fakeLauncher { return &fakeLauncher{workflows: map[string]runs.WorkflowInfo{}} }

func (f *fakeLauncher) Start(_ context.Context, p runs.StartParams) (runs.StartResult, error) {
	if f.beforeStart != nil {
		f.beforeStart()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, p.WorkflowID)
	if existing, ok := f.workflows[p.WorkflowID]; ok {
		return runs.StartResult{TemporalRunID: existing.TemporalRunID}, runs.ErrAlreadyStarted
	}
	if f.startErr != nil && !f.acceptOnErr {
		return runs.StartResult{}, f.startErr
	}
	info := runs.WorkflowInfo{TemporalRunID: "trun-" + p.RunID.String()[:8], Running: true}
	f.workflows[p.WorkflowID] = info
	if f.startErr != nil {
		return runs.StartResult{}, f.startErr
	}
	return runs.StartResult{TemporalRunID: info.TemporalRunID}, nil
}

func (f *fakeLauncher) Describe(_ context.Context, id string) (runs.WorkflowInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.describeErr != nil {
		return runs.WorkflowInfo{}, f.describeErr
	}
	info, ok := f.workflows[id]
	if !ok {
		return runs.WorkflowInfo{}, runs.ErrNotFound
	}
	return info, nil
}

func (f *fakeLauncher) Cancel(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	if f.cancelErr != nil {
		return f.cancelErr
	}
	if _, ok := f.workflows[id]; !ok {
		return runs.ErrNotFound
	}
	return nil
}

func (f *fakeLauncher) SignalEvent(context.Context, string, runs.EventSignal) error { return nil }

func (f *fakeLauncher) Signal(_ context.Context, id string, _ runs.ApprovalSignal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.workflows[id]; !ok {
		return runs.ErrNotFound
	}
	return nil
}

type env struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	ns      uuid.UUID
	job     uuid.UUID
	version uuid.UUID
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)
	ns, err := q.EnsureNamespace(ctx, "team-a")
	if err != nil {
		t.Fatalf("namespace: %v", err)
	}
	if err := q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: ns.ID, Name: "job"}); err != nil {
		t.Fatalf("job: %v", err)
	}
	job, err := q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: ns.ID, Name: "job"})
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	sum := sha256.Sum256([]byte("{}"))
	v, err := q.InsertJobVersion(ctx, db.InsertJobVersionParams{
		NamespaceID: ns.ID, JobID: job.ID, Version: 1, Spec: []byte("{}"), CodeRef: "image:1", SpecDigest: sum[:],
	})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	return &env{pool: pool, q: q, ns: ns.ID, job: job.ID, version: v.ID}
}

func (e *env) newRun(t *testing.T) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := e.q.InsertRun(context.Background(), db.InsertRunParams{
		ID: id, NamespaceID: e.ns, JobID: e.job, JobVersionID: e.version, Inputs: []byte("{}"), WorkflowID: runs.WorkflowID(id),
		TriggeredBy: runs.TriggerAPI,
	}); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	return id
}

func (e *env) status(t *testing.T, id uuid.UUID) db.GetRunRow {
	t.Helper()
	r, err := e.q.GetRun(context.Background(), db.GetRunParams{NamespaceID: e.ns, ID: id})
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	return r
}

// setStatus writes a status as the orchestrator would.
func (e *env) setStatus(t *testing.T, id uuid.UUID, status string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), "UPDATE runs SET status = $1 WHERE id = $2", status, id); err != nil {
		t.Fatalf("set status: %v", err)
	}
}

func future() time.Time { return time.Now().Add(time.Hour) }

func newService(e *env, l runs.Launcher, now func() time.Time) *runs.Service {
	return runs.NewService(e.q, l, slog.New(slog.DiscardHandler), runs.Config{Now: now, StartMaxAttempts: 3})
}

var errTimeout = errors.New("context deadline exceeded")

func TestLaunchOutcomes(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(f *fakeLauncher)
		wantErr     error
		wantStatus  string
		wantStarts  int
		wantRunID   bool
		describeErr error
	}{
		{
			name:       "accepted",
			setup:      func(*fakeLauncher) {},
			wantStatus: runs.StatusRunning, wantStarts: 1, wantRunID: true,
		},
		{
			name:       "accepted but the call timed out",
			setup:      func(f *fakeLauncher) { f.startErr = errTimeout; f.acceptOnErr = true },
			wantStatus: runs.StatusRunning, wantStarts: 1, wantRunID: true,
		},
		{
			name:       "ambiguous and not visible stays pending",
			setup:      func(f *fakeLauncher) { f.startErr = errTimeout },
			wantStatus: runs.StatusPending, wantStarts: 1,
		},
		{
			name: "ambiguous and describe fails stays pending",
			setup: func(f *fakeLauncher) {
				f.startErr = errTimeout
				f.acceptOnErr = true
				f.describeErr = errTimeout
			},
			wantStatus: runs.StatusPending, wantStarts: 1,
		},
		{
			name:       "rejected fails the run",
			setup:      func(f *fakeLauncher) { f.startErr = runs.ErrRejected },
			wantErr:    runs.ErrRejected,
			wantStatus: runs.StatusFailed, wantStarts: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			f := newFake()
			tt.setup(f)
			s := newService(e, f, time.Now)
			id := e.newRun(t)
			err := s.Launch(context.Background(), e.ns, id, e.version)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("Launch err = %v, want %v", err, tt.wantErr)
			}
			r := e.status(t, id)
			if r.Status != tt.wantStatus {
				t.Fatalf("status = %s, want %s", r.Status, tt.wantStatus)
			}
			if len(f.starts) != tt.wantStarts {
				t.Fatalf("starts = %d, want %d", len(f.starts), tt.wantStarts)
			}
			if r.TemporalRunID.Valid != tt.wantRunID {
				t.Fatalf("temporal run id set = %v, want %v", r.TemporalRunID.Valid, tt.wantRunID)
			}
			if len(f.workflows) > 1 {
				t.Fatalf("workflows = %d, want at most 1", len(f.workflows))
			}
		})
	}
}

func TestLaunchAlreadyStarted(t *testing.T) {
	e := newEnv(t)
	f := newFake()
	s := newService(e, f, time.Now)
	id := e.newRun(t)
	f.workflows[runs.WorkflowID(id)] = runs.WorkflowInfo{TemporalRunID: "existing", Running: true}
	if err := s.Launch(context.Background(), e.ns, id, e.version); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	r := e.status(t, id)
	if r.Status != runs.StatusRunning || r.TemporalRunID.String != "existing" {
		t.Fatalf("run = %s/%s, want running/existing", r.Status, r.TemporalRunID.String)
	}
	if len(f.workflows) != 1 {
		t.Fatalf("workflows = %d, want 1", len(f.workflows))
	}
}

// TestCompletionRacesStart: the orchestrator finishes the run between the
// API's insert and its pending->running update. The API must not overwrite
// the terminal status, and later calls leave it alone.
func TestCompletionRacesStart(t *testing.T) {
	for _, terminal := range []string{runs.StatusSucceeded, runs.StatusFailed, runs.StatusCancelled} {
		t.Run(terminal, func(t *testing.T) {
			e := newEnv(t)
			f := newFake()
			s := newService(e, f, future)
			id := e.newRun(t)
			f.beforeStart = func() { e.setStatus(t, id, terminal) }
			if err := s.Launch(context.Background(), e.ns, id, e.version); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if got := e.status(t, id).Status; got != terminal {
				t.Fatalf("after start: status = %s, want %s", got, terminal)
			}
			if err := s.Cancel(context.Background(), e.ns, id); !errors.Is(err, runs.ErrRunFinished) {
				t.Fatalf("Cancel err = %v, want ErrRunFinished", err)
			}
			if _, err := s.ReconcileOnce(context.Background()); err != nil {
				t.Fatalf("ReconcileOnce: %v", err)
			}
			if got := e.status(t, id).Status; got != terminal {
				t.Fatalf("after cancel and reconcile: status = %s, want %s", got, terminal)
			}
		})
	}
}

// TestRejectedStartDoesNotOverwriteTerminal: a rejection arriving after the
// orchestrator finished the run must not fail it.
func TestRejectedStartDoesNotOverwriteTerminal(t *testing.T) {
	e := newEnv(t)
	f := newFake()
	f.startErr = runs.ErrRejected
	s := newService(e, f, time.Now)
	id := e.newRun(t)
	f.beforeStart = func() { e.setStatus(t, id, runs.StatusSucceeded) }
	_ = s.Launch(context.Background(), e.ns, id, e.version)
	if got := e.status(t, id).Status; got != runs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", got)
	}
}

func TestReconcilePending(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFake()
	f.startErr = errTimeout
	s := newService(e, f, future)

	// Two ambiguous starts that Temporal did not record.
	visible, invisible := e.newRun(t), e.newRun(t)
	for _, id := range []uuid.UUID{visible, invisible} {
		if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
			t.Fatalf("Launch: %v", err)
		}
		if got := e.status(t, id).Status; got != runs.StatusPending {
			t.Fatalf("status = %s, want pending", got)
		}
	}
	// The first start did land in Temporal after all.
	f.workflows[runs.WorkflowID(visible)] = runs.WorkflowInfo{TemporalRunID: "late", Running: true}
	f.startErr = nil

	if _, err := s.ReconcileOnce(ctx); err != nil {
		t.Fatalf("ReconcileOnce: %v", err)
	}
	if r := e.status(t, visible); r.Status != runs.StatusRunning || r.TemporalRunID.String != "late" {
		t.Fatalf("visible run = %s/%s, want running/late", r.Status, r.TemporalRunID.String)
	}
	// The invisible one was started again with the same workflow ID.
	r := e.status(t, invisible)
	if r.Status != runs.StatusRunning {
		t.Fatalf("invisible run = %s, want running", r.Status)
	}
	var restarts int
	for _, wf := range f.starts {
		if wf == runs.WorkflowID(invisible) {
			restarts++
		}
	}
	if restarts != 2 {
		t.Fatalf("starts of invisible run = %d, want 2", restarts)
	}
	if len(f.workflows) != 2 {
		t.Fatalf("workflows = %d, want 2", len(f.workflows))
	}
}

func TestReconcileGivesUpAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFake()
	f.startErr = errTimeout
	s := newService(e, f, future)
	id := e.newRun(t)
	if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	for i := 0; i < 5; i++ {
		// Clear the lease so every pass claims the run again.
		if _, err := e.pool.Exec(ctx, "UPDATE runs SET last_checked_at = NULL WHERE id = $1", id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatalf("ReconcileOnce: %v", err)
		}
	}
	r := e.status(t, id)
	if r.Status != runs.StatusFailed || r.StartAttempts != 3 {
		t.Fatalf("run = %s after %d attempts, want failed after 3", r.Status, r.StartAttempts)
	}
}

func TestCancel(t *testing.T) {
	ctx := context.Background()

	t.Run("running workflow", func(t *testing.T) {
		e := newEnv(t)
		f := newFake()
		s := newService(e, f, time.Now)
		id := e.newRun(t)
		if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
			t.Fatal(err)
		}
		if err := s.Cancel(ctx, e.ns, id); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		r := e.status(t, id)
		if r.Status != runs.StatusCancelling || !r.CancelRequestedAt.Valid {
			t.Fatalf("run = %s, want cancelling with a request time", r.Status)
		}
		if len(f.cancels) != 1 {
			t.Fatalf("cancels = %d, want 1", len(f.cancels))
		}
	})

	t.Run("unknown run", func(t *testing.T) {
		e := newEnv(t)
		s := newService(e, newFake(), time.Now)
		if err := s.Cancel(ctx, e.ns, uuid.New()); !errors.Is(err, runs.ErrRunNotFound) {
			t.Fatalf("err = %v, want ErrRunNotFound", err)
		}
	})

	t.Run("not found is not cancelled until the grace period passes", func(t *testing.T) {
		e := newEnv(t)
		f := newFake()
		f.startErr = errTimeout
		now := time.Now()
		clock := &now
		s := newService(e, f, func() time.Time { return *clock })
		id := e.newRun(t)
		if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
			t.Fatal(err)
		}
		if err := s.Cancel(ctx, e.ns, id); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		if got := e.status(t, id).Status; got != runs.StatusCancelling {
			t.Fatalf("status = %s, want cancelling", got)
		}

		// Within the grace period the reconciler leaves it cancelling and
		// never re-starts a run with a cancel request.
		later := now.Add(time.Minute)
		clock = &later
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.status(t, id).Status; got != runs.StatusCancelling {
			t.Fatalf("within grace: status = %s, want cancelling", got)
		}
		if len(f.starts) != 1 {
			t.Fatalf("starts = %d, want 1 (no restart after a cancel request)", len(f.starts))
		}

		muchLater := now.Add(time.Hour)
		clock = &muchLater
		if _, err := e.pool.Exec(ctx, "UPDATE runs SET last_checked_at = NULL WHERE id = $1", id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.status(t, id).Status; got != runs.StatusCancelled {
			t.Fatalf("after grace: status = %s, want cancelled", got)
		}
	})

	t.Run("started run whose workflow is not found stays cancelling", func(t *testing.T) {
		e := newEnv(t)
		f := newFake()
		s := newService(e, f, future)
		id := e.newRun(t)
		if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
			t.Fatal(err)
		}
		delete(f.workflows, runs.WorkflowID(id))
		if err := s.Cancel(ctx, e.ns, id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if got := e.status(t, id).Status; got != runs.StatusCancelling {
			t.Fatalf("status = %s, want cancelling", got)
		}
	})

	t.Run("reconciler re-sends cancel to a running workflow", func(t *testing.T) {
		e := newEnv(t)
		f := newFake()
		s := newService(e, f, future)
		id := e.newRun(t)
		if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
			t.Fatal(err)
		}
		f.cancelErr = errTimeout
		if err := s.Cancel(ctx, e.ns, id); err != nil {
			t.Fatal(err)
		}
		f.cancelErr = nil
		if _, err := s.ReconcileOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if len(f.cancels) != 2 {
			t.Fatalf("cancels = %d, want 2", len(f.cancels))
		}
		if got := e.status(t, id).Status; got != runs.StatusCancelling {
			t.Fatalf("status = %s, want cancelling", got)
		}
	})
}

func TestReconcileLease(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFake()
	f.startErr = errTimeout
	s := newService(e, f, future)
	id := e.newRun(t)
	if err := s.Launch(ctx, e.ns, id, e.version); err != nil {
		t.Fatal(err)
	}
	// A run younger than MinAge is not claimed.
	young := runs.NewService(e.q, f, slog.New(slog.DiscardHandler), runs.Config{})
	if n, err := young.ReconcileOnce(ctx); err != nil || n != 0 {
		t.Fatalf("young run: checked %d (err %v), want 0", n, err)
	}
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("first pass: checked %d (err %v), want 1", n, err)
	}
	// The lease keeps a second replica (real clock) away right after a pass.
	if n, err := young.ReconcileOnce(ctx); err != nil || n != 0 {
		t.Fatalf("leased run: checked %d (err %v), want 0", n, err)
	}
}

// TestStartFailedQueuesAlert covers MarkRunStartFailed, which the launch and
// the reconciler use for a start Temporal rejected.
func TestStartFailedQueuesAlert(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if _, err := e.q.UpsertNotificationSettings(ctx, db.UpsertNotificationSettingsParams{
		NamespaceID: e.ns, SlackUrlSealed: []byte("sealed"), SlackHost: "hooks.slack.com",
		Events: []string{"run_failed"}, Jobs: []string{},
	}); err != nil {
		t.Fatalf("settings: %v", err)
	}
	alerts := func(id uuid.UUID) int {
		t.Helper()
		var n int
		if err := e.pool.QueryRow(ctx,
			"SELECT count(*) FROM notifications WHERE namespace_id = $1 AND dedupe_key = $2 AND status = 'pending'",
			e.ns, "run_failed:"+id.String()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	f := newFake()
	f.startErr = runs.ErrRejected
	s := newService(e, f, time.Now)
	id := e.newRun(t)
	_ = s.Launch(ctx, e.ns, id, e.version)
	if got := e.status(t, id).Status; got != runs.StatusFailed {
		t.Fatalf("status = %s, want failed", got)
	}
	if n := alerts(id); n != 1 {
		t.Fatalf("alerts = %d, want 1", n)
	}

	// The query on its own: the first call ends the run and returns 1 row,
	// a repeat changes nothing and queues nothing more.
	again := e.newRun(t)
	for i, want := range []int64{1, 0} {
		n, err := e.q.MarkRunStartFailed(ctx, db.MarkRunStartFailedParams{NamespaceID: e.ns, ID: again, Error: "rejected"})
		if err != nil || n != want {
			t.Fatalf("call %d: %d rows, %v; want %d", i, n, err, want)
		}
	}
	if n := alerts(again); n != 1 {
		t.Fatalf("alerts = %d, want 1", n)
	}

	// A run that is no longer pending is not touched.
	done := e.newRun(t)
	e.setStatus(t, done, runs.StatusSucceeded)
	if n, err := e.q.MarkRunStartFailed(ctx, db.MarkRunStartFailedParams{NamespaceID: e.ns, ID: done, Error: "x"}); err != nil || n != 0 {
		t.Fatalf("terminal run: %d, %v", n, err)
	}
	if n := alerts(done); n != 0 {
		t.Fatalf("alerts = %d, want 0", n)
	}
}

func TestRunReconcilerCallsOnPass(t *testing.T) {
	e := newEnv(t)
	passes := make(chan time.Duration, 8)
	hook := func(_ context.Context, d time.Duration) { passes <- d }
	svc := runs.NewService(e.q, newFake(), slog.New(slog.DiscardHandler), runs.Config{OnPass: hook})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.RunReconciler(ctx, 10*time.Millisecond) }()
	select {
	case d := <-passes:
		if d != 10*time.Millisecond {
			t.Errorf("OnPass interval = %v, want 10ms", d)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OnPass was not called after a successful pass")
	}
	cancel()
	<-done
}

func TestRunReconcilerSkipsOnPassWhenPassFails(t *testing.T) {
	e := newEnv(t)
	e.pool.Close() // every claim now fails
	called := make(chan struct{}, 1)
	hook := func(context.Context, time.Duration) { called <- struct{}{} }
	svc := runs.NewService(e.q, newFake(), slog.New(slog.DiscardHandler), runs.Config{OnPass: hook})

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	svc.RunReconciler(ctx, 10*time.Millisecond)
	select {
	case <-called:
		t.Error("OnPass was called after a failed pass")
	default:
	}
}
