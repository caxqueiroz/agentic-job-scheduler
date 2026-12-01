package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// classifier builds a failure classifier on the harness's database.
func (h *harness) classifier(cfg api.FailureClassifierConfig) *api.FailureClassifier {
	h.t.Helper()
	c, err := api.NewTestFailureClassifier(api.Deps{
		Pool: h.pool, Logger: slog.New(slog.NewJSONHandler(h.logs, nil)),
	}, cfg)
	if err != nil {
		h.t.Fatalf("classifier: %v", err)
	}
	return c
}

// storedClass is a run's stored failure class and task; ok is false when the
// run has no row.
func (h *harness) storedClass(ns string, runID uuid.UUID) (class ajsv1.FailureClass, task string, ok bool) {
	h.t.Helper()
	var c int16
	err := h.pool.QueryRow(context.Background(),
		`SELECT failure_class, task_id FROM run_failure_classes WHERE namespace_id = $1 AND run_id = $2`,
		h.namespaceUUID(ns), runID).Scan(&c, &task)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", false
	}
	if err != nil {
		h.t.Fatalf("read failure class: %v", err)
	}
	return ajsv1.FailureClass(c), task, true
}

// pastNow is a base time an hour ago: runs seeded around it finished long
// enough ago for the classifier to claim them.
func pastNow() time.Time {
	return time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
}

func runOnce(t *testing.T, c *api.FailureClassifier) int {
	t.Helper()
	n, err := c.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	return n
}

func TestClassifierStoresCause(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed: deadline exceeded", now)
	h.seedFailedTask("team-a", run, "fetch", "context deadline exceeded", "Timeout")

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 1 {
		t.Fatalf("classified %d, want 1", n)
	}
	class, task, ok := h.storedClass("team-a", run)
	if !ok || class != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT || task != "fetch" {
		t.Fatalf("stored = %v %q %v, want TIMEOUT fetch", class, task, ok)
	}
}

func TestClassifierSkipsClassified(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)
	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("first pass classified %d, want 1", n)
	}
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("second pass classified %d, want 0", n)
	}
}

func TestClassifierNewestFirst(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	older := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(-time.Hour))
	newer := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)

	c := h.classifier(api.FailureClassifierConfig{Batch: 1})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("first pass classified %d, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", newer); !ok {
		t.Fatal("newer run not classified first")
	}
	if _, _, ok := h.storedClass("team-a", older); ok {
		t.Fatal("older run classified in the first pass of one")
	}
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("second pass classified %d, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", older); !ok {
		t.Fatal("older run not classified in the second pass")
	}
}

// One pass claims failed runs of every namespace and stores each under its
// own namespace.
func TestClassifierClaimsAcrossNamespaces(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	ajob, avs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	a := h.seedFailedRun("team-a", ajob, avs[0], "failed", "boom", now)
	bjob, bvs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"fetch"}, nil))
	b := h.seedFailedRun("team-b", bjob, bvs[0], "failed", "boom", now.Add(-time.Minute))

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 2 {
		t.Fatalf("classified %d, want 2", n)
	}
	if _, _, ok := h.storedClass("team-a", a); !ok {
		t.Error("team-a run not classified")
	}
	if _, _, ok := h.storedClass("team-b", b); !ok {
		t.Error("team-b run not classified")
	}
}

// The claim reads one namespace, which it takes as a parameter like every
// query on run data.
func TestClaimUnclassifiedFailedRunsScopedToNamespace(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	ajob, avs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	a := h.seedFailedRun("team-a", ajob, avs[0], "failed", "boom", now)
	bjob, bvs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"fetch"}, nil))
	b := h.seedFailedRun("team-b", bjob, bvs[0], "failed", "boom", now)

	ctx := context.Background()
	for _, tt := range []struct {
		ns   string
		want uuid.UUID
	}{{"team-a", a}, {"team-b", b}} {
		t.Run(tt.ns, func(t *testing.T) {
			ns := h.namespaceUUID(tt.ns)
			tx, err := h.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			rows, err := h.q.WithTx(tx).ClaimUnclassifiedFailedRuns(ctx, db.ClaimUnclassifiedFailedRunsParams{
				NamespaceID: ns, BeforeAt: time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC), BeforeID: uuid.Max, RowLimit: 10,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].ID != tt.want || rows[0].NamespaceID != ns {
				t.Fatalf("claimed %+v, want only run %s", rows, tt.want)
			}
		})
	}
}

// A run that finished in the last 10 seconds waits, so task rows indexed
// late land before it is classified.
func TestClassifierSkipsFreshRuns(t *testing.T) {
	h := newHarness(t)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", time.Now().UTC().Add(-2*time.Second))
	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("fresh run classified: %d", n)
	}
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE runs SET finished_at = now() - interval '11 seconds' WHERE id = $1`, run); err != nil {
		t.Fatal(err)
	}
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("settled run classified %d, want 1", n)
	}
}

func TestClassifierIgnoresOtherStatuses(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	ok := h.seedFailedRun("team-a", job, vs[0], "succeeded", "", now)
	cancelled := h.seedFailedRun("team-a", job, vs[0], "cancelled", "cancelled by user", now)

	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 0 {
		t.Fatalf("classified %d, want 0", n)
	}
	for _, id := range []uuid.UUID{ok, cancelled} {
		if _, _, stored := h.storedClass("team-a", id); stored {
			t.Errorf("run %s has a failure class", id)
		}
	}
}

// A run whose failure input cannot be built is stored as unspecified, so it
// is not tried again on every pass, and only its id is logged.
func TestClassifierStoresBrokenRunUnspecified(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, error, outputs, started_at, finished_at)
		 VALUES ($1, $2, 'fetch', 1, 'failed', 'synthetic-task-error', '"synthetic-stored-output"'::jsonb, now(), now())`,
		h.namespaceUUID("team-a"), run); err != nil {
		t.Fatalf("insert task run: %v", err)
	}

	c := h.classifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("classified %d, want 1", n)
	}
	class, task, ok := h.storedClass("team-a", run)
	if !ok || class != ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED || task != "" {
		t.Fatalf("stored = %v %q %v, want UNSPECIFIED", class, task, ok)
	}
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("broken run classified again: %d", n)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, run.String()) {
		t.Errorf("logs do not name the run: %s", logs)
	}
	for _, frag := range []string{"synthetic-task-error", "synthetic-stored-output", "synthetic-stored"} {
		if strings.Contains(logs, frag) {
			t.Errorf("logs hold stored run data %q: %s", frag, logs)
		}
	}
}

// flakyLogs is a log store whose reads fail like a lost connection while
// fail is set, and go to the database otherwise.
type flakyLogs struct {
	api.LogStore
	fail atomic.Bool
}

func (f *flakyLogs) ListLastTaskLogs(ctx context.Context, arg db.ListLastTaskLogsParams) ([]db.TaskLog, error) {
	if f.fail.Load() {
		return nil, errors.New("synthetic-connection-reset")
	}
	return f.LogStore.ListLastTaskLogs(ctx, arg)
}

// A database error while gathering a run's failure input stores nothing for
// that run and does not hold up the runs after it: the pass goes on, stores
// them, and reports an error. The same classifier tries the run again on the
// next pass, in the backlog and in the steady state. Logs and errors hold no
// raw error text.
func TestClassifierTransientErrorRetries(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	older := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(-time.Minute))
	newer := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed", now)
	h.seedFailedTask("team-a", newer, "fetch", "context deadline exceeded", "Timeout")

	logs := &flakyLogs{LogStore: db.New(h.pool)}
	logs.fail.Store(true)
	c, err := api.NewTestFailureClassifier(api.Deps{
		Pool: h.pool, Logger: slog.New(slog.NewJSONHandler(h.logs, nil)), Logs: logs,
	}, api.FailureClassifierConfig{})
	if err != nil {
		t.Fatal(err)
	}
	failing := func(wantStored int) {
		t.Helper()
		n, err := c.RunOnce(context.Background())
		if err == nil || n != wantStored {
			t.Fatalf("RunOnce = %d, %v; want %d and an error", n, err, wantStored)
		}
		if strings.Contains(err.Error(), "synthetic-connection-reset") {
			t.Errorf("pass error holds the raw error: %v", err)
		}
	}
	// The newer run fails; the older one behind it is still classified.
	failing(1)
	if _, _, ok := h.storedClass("team-a", newer); ok {
		t.Error("run stored after a database error")
	}
	if _, _, ok := h.storedClass("team-a", older); !ok {
		t.Error("older run behind the failing one not classified")
	}

	logs.fail.Store(false)
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("retry classified %d, want 1", n)
	}
	if class, _, _ := h.storedClass("team-a", newer); class != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT {
		t.Fatalf("retried run class = %v, want TIMEOUT", class)
	}

	// Drained: a recent run that fails is tried again too.
	recent := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed", time.Now().UTC().Add(-time.Minute))
	h.seedFailedTask("team-a", recent, "fetch", "context deadline exceeded", "Timeout")
	logs.fail.Store(true)
	failing(0)
	logs.fail.Store(false)
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("steady retry classified %d, want 1", n)
	}
	if class, _, _ := h.storedClass("team-a", recent); class != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT {
		t.Fatalf("recent run class = %v, want TIMEOUT", class)
	}
	if logs := h.logs.String(); strings.Contains(logs, "synthetic-connection-reset") {
		t.Errorf("logs hold the raw error: %s", logs)
	}
}

// claimProbe explains every ClaimUnclassifiedFailedRuns the classifier sends,
// just before it runs, on another connection in a transaction it rolls back,
// and records how many rows of runs the claim reads. Seq scans, bitmap scans
// and sorts are off for the explain, so a test table of a few hundred rows
// gets the plan a large one does: the ordered index walk the count is about.
type claimProbe struct {
	t        *testing.T
	pool     *pgxpool.Pool
	mu       sync.Mutex
	examined []float64
}

func (p *claimProbe) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if !strings.Contains(d.SQL, "name: ClaimUnclassifiedFailedRuns") {
		return ctx
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		p.t.Errorf("probe begin: %v", err)
		return ctx
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, set := range []string{"SET LOCAL enable_seqscan = off", "SET LOCAL enable_bitmapscan = off", "SET LOCAL enable_sort = off"} {
		if _, err := tx.Exec(ctx, set); err != nil {
			p.t.Errorf("probe settings: %v", err)
			return ctx
		}
	}
	var raw []byte
	if err := tx.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+d.SQL, d.Args...).Scan(&raw); err != nil {
		p.t.Errorf("probe explain: %v", err)
		return ctx
	}
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		p.t.Errorf("probe plan json: %v", err)
		return ctx
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.examined = append(p.examined, rowsExamined(doc[0].Plan, "runs"))
	return ctx
}

func (p *claimProbe) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// take returns the rows of runs each claim read since the last call.
func (p *claimProbe) take() []float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.examined
	p.examined = nil
	return out
}

// probedClassifier is a classifier whose pool runs every claim through a
// claimProbe.
func (h *harness) probedClassifier(cfg api.FailureClassifierConfig) (*api.FailureClassifier, *claimProbe) {
	h.t.Helper()
	probe := &claimProbe{t: h.t, pool: h.pool}
	pcfg := h.pool.Config()
	pcfg.ConnConfig.Tracer = probe
	pool, err := pgxpool.NewWithConfig(context.Background(), pcfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(pool.Close)
	c, err := api.NewTestFailureClassifier(api.Deps{
		Pool: pool, Logger: slog.New(slog.NewJSONHandler(h.logs, nil)),
	}, cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	return c, probe
}

// seedFailedRuns inserts n failed runs of one job, a minute apart, the newest
// finished an hour ago.
func (h *harness) seedFailedRuns(ns string, job, version uuid.UUID, n int) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, error, workflow_id, created_at, started_at, finished_at)
		 SELECT $1, $2, $3, 'failed', 'boom', gen_random_uuid()::text, x.t, x.t, x.t + interval '2 seconds'
		 FROM generate_series(1, $4::int) g, LATERAL (SELECT now() - interval '1 hour' - g * interval '1 minute' AS t) x`,
		h.namespaceUUID(ns), job, version, n); err != nil {
		h.t.Fatalf("insert runs: %v", err)
	}
}

// The backlog drains in linear time: each pass claims below where the last
// one stopped, so it reads about one batch of runs, not every run already
// classified.
func TestClassifierDrainIsLinear(t *testing.T) {
	h := newHarness(t)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	h.seedFailedRuns("team-a", job, vs[0], 250)
	const batch = 100
	c, probe := h.probedClassifier(api.FailureClassifierConfig{Batch: batch})

	for i, want := range []int{100, 100, 50, 0} {
		if n := runOnce(t, c); n != want {
			t.Fatalf("pass %d classified %d, want %d", i+1, n, want)
		}
		claims := probe.take()
		if len(claims) == 0 {
			t.Fatalf("pass %d: no claim seen", i+1)
		}
		for _, rows := range claims {
			t.Logf("pass %d: claim read %v rows of runs", i+1, rows)
			if rows > batch {
				t.Errorf("pass %d: claim read %v rows of runs, want at most a batch (%d)", i+1, rows, batch)
			}
		}
	}
	var left int
	if err := h.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM runs r WHERE status = 'failed' AND NOT EXISTS (
		   SELECT 1 FROM run_failure_classes c WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d runs left unclassified (%v)", left, err)
	}
}

// Once the backlog is drained the claim reads recent runs only. A run that
// is old but unclassified (here inserted after the drain) waits for the next
// start of the classifier, which drains the backlog again.
func TestClassifierSteadyStateReadsRecentRuns(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)
	c, probe := h.probedClassifier(api.FailureClassifierConfig{})
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("drain classified %d, want 1", n)
	}

	old := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now.Add(-time.Hour))
	probe.take()
	if n := runOnce(t, c); n != 0 {
		t.Fatalf("steady state classified %d old runs, want 0", n)
	}
	for _, rows := range probe.take() {
		if rows != 0 {
			t.Errorf("steady claim read %v rows of runs, want 0 (nothing recent)", rows)
		}
	}
	recent := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", time.Now().UTC().Add(-time.Minute))
	if n := runOnce(t, c); n != 1 {
		t.Fatalf("steady state classified %d recent runs, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", recent); !ok {
		t.Fatal("recent run not classified")
	}
	if _, _, ok := h.storedClass("team-a", old); ok {
		t.Fatal("old run classified in the steady state")
	}

	// A restart drains again and finds it.
	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 1 {
		t.Fatalf("restart classified %d, want 1", n)
	}
	if _, _, ok := h.storedClass("team-a", old); !ok {
		t.Fatal("old run not classified after a restart")
	}
}

func TestClassifierRunStopsWithContext(t *testing.T) {
	h := newHarness(t)
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch"}, nil))
	run := h.seedFailedRun("team-a", job, vs[0], "failed", "boom", now)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.classifier(api.FailureClassifierConfig{Interval: 10 * time.Millisecond}).Run(ctx)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, _, ok := h.storedClass("team-a", run); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not classify the run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop with its context")
	}
}

func TestListRunsFailureClassFilter(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := pastNow()
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"fetch", "store"}, nil))
	timeout := h.seedFailedRun("team-a", job, vs[0], "failed", "task fetch failed", now.Add(-time.Hour))
	h.seedFailedTask("team-a", timeout, "fetch", "context deadline exceeded", "Timeout")
	tool := h.seedFailedRun("team-a", job, vs[0], "failed", "task store failed", now)
	h.seedFailedTask("team-a", tool, "store", "tool call failed: bad arguments", "ToolError")
	// The same cause in another namespace is never returned.
	ojob, ovs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"fetch"}, nil))
	other := h.seedFailedRun("team-b", ojob, ovs[0], "failed", "task fetch failed", now)
	h.seedFailedTask("team-b", other, "fetch", "context deadline exceeded", "Timeout")
	if n := runOnce(t, h.classifier(api.FailureClassifierConfig{})); n != 3 {
		t.Fatalf("classified %d, want 3", n)
	}

	list := func(req *ajsv1.ListRunsRequest) ([]string, error) {
		resp, err := c.runs.ListRuns(context.Background(), connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		var ids []string
		for _, r := range resp.Msg.GetRuns() {
			ids = append(ids, r.GetId())
		}
		return ids, nil
	}
	tests := []struct {
		name    string
		classes []ajsv1.FailureClass
		want    []string
	}{
		{"timeout", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT}, []string{timeout.String()}},
		{"tool error", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR}, []string{tool.String()}},
		{"either", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT, ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR},
			[]string{tool.String(), timeout.String()}},
		{"none stored", []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_MODEL_REFUSAL}, nil},
		{"no filter", nil, []string{tool.String(), timeout.String()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := list(&ajsv1.ListRunsRequest{FailureClasses: tt.classes})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("runs = %v, want %v", got, tt.want)
			}
		})
	}
	// Waiting runs are never failed: the filter still applies.
	got, err := list(&ajsv1.ListRunsRequest{
		FailureClasses: []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT}, WaitingForApproval: true,
	})
	if err != nil || len(got) != 0 {
		t.Fatalf("waiting with a class = %v, %v; want none", got, err)
	}
	if _, err := list(&ajsv1.ListRunsRequest{FailureClasses: []ajsv1.FailureClass{99}}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown class: %v, want invalid_argument", err)
	}
}
