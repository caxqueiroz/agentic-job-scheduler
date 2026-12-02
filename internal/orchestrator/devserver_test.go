package orchestrator

// Tests against a real Temporal server (the Temporal CLI's dev server,
// started on a free local port). They check what Temporal's test
// environment cannot: that shutdown waits for activities to acknowledge a
// cancel, and the wiring from runs.Service (StartRun, CancelRun) to RunJob.
// With -record-histories (or AJS_RECORD_HISTORIES=1) they also write the replay histories in
// testdata/histories.
//
// Environment:
//   - AJS_TEMPORAL=skip: skip these tests.
//   - AJS_REQUIRE_TEMPORAL=1: fail instead of skipping when the dev server
//     cannot start.
//   - AJS_TEMPORAL_CLI: path of a local temporal binary to use instead of
//     downloading the pinned version.

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

// temporalCLIVersion is the pinned Temporal CLI that provides the dev server.
const temporalCLIVersion = "v1.4.1"

const historiesDir = "testdata/histories"

// recordHistories rewrites testdata/histories: go test ./internal/orchestrator -run TestDevServer -args -record-histories
var recordHistories = flag.Bool("record-histories", false, "write the replay histories in testdata/histories")

var (
	devOnce   sync.Once
	devServer *testsuite.DevServer
	devErr    error
)

func TestMain(m *testing.M) {
	code := testdb.Run(m)
	if devServer != nil {
		_ = devServer.Stop()
	}
	os.Exit(code)
}

func quietLogger() temporallog.Logger {
	return temporallog.NewStructuredLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
}

// temporalClient returns a client of the shared dev server.
func temporalClient(t *testing.T) client.Client {
	t.Helper()
	if os.Getenv("AJS_TEMPORAL") == "skip" {
		t.Skip("AJS_TEMPORAL=skip")
	}
	devOnce.Do(func() {
		opts := testsuite.DevServerOptions{
			// A fixed identity keeps host names out of the recorded histories.
			ClientOptions: &client.Options{Namespace: "default", Logger: quietLogger(), Identity: "ajs-test"},
			LogLevel:      "error",
		}
		if path := os.Getenv("AJS_TEMPORAL_CLI"); path != "" {
			opts.ExistingPath = path
		} else {
			opts.CachedDownload = testsuite.CachedDownload{Version: temporalCLIVersion}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		devServer, devErr = testsuite.StartDevServer(ctx, opts)
	})
	if devErr != nil {
		if os.Getenv("AJS_REQUIRE_TEMPORAL") == "1" {
			t.Fatalf("start Temporal dev server: %v", devErr)
		}
		t.Skipf("Temporal dev server unavailable: %v", devErr)
	}
	return devServer.Client()
}

// devRun is one run on the dev server, with its own queues.
type devRun struct {
	t     *testing.T
	c     client.Client
	store *fakeStore
	ns    string
	queue string // orchestrator queue
}

// startWorkers starts an orchestrator worker (RunJob over a fake store) and
// a worker on the job's queue that runs the fake Python tasks.
func startWorkers(t *testing.T, c client.Client, s *ajsv1.JobSpec, acts *Activities, ns string, tasks map[string]taskFunc) string {
	t.Helper()
	queue := "orch-" + uuid.NewString()
	ow := worker.New(c, queue, worker.Options{})
	Register(ow, acts)
	if err := ow.Start(); err != nil {
		t.Fatalf("start worker: %v", err)
	}
	t.Cleanup(ow.Stop)
	startJobWorker(t, c, s, ns, tasks)
	return queue
}

// startJobWorker stands in for the job's Python worker: it runs the fake
// tasks on the job's queue.
func startJobWorker(t *testing.T, c client.Client, s *ajsv1.JobSpec, ns string, tasks map[string]taskFunc) {
	t.Helper()
	jw := worker.New(c, TaskQueueFor(ns, s.GetName()), worker.Options{})
	for _, task := range s.GetTasks() {
		if task.GetFunction() == "" {
			continue
		}
		fn := tasks[task.GetId()]
		if fn == nil {
			fn = succeed(nil)
		}
		jw.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: task.GetFunction()})
	}
	if err := jw.Start(); err != nil {
		t.Fatalf("start job worker: %v", err)
	}
	t.Cleanup(jw.Stop)
}

func newDevRun(t *testing.T, s *ajsv1.JobSpec, tasks func(*fakeStore) map[string]taskFunc) *devRun {
	t.Helper()
	c := temporalClient(t)
	// A unique job name gives each test its own job queue.
	s.Name = fmt.Sprintf("%s-%s", s.GetName(), uuid.NewString()[:8])
	data, err := protojson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{spec: data, inputs: []byte(`{"ticket":"synthetic"}`), jobName: s.GetName()}
	ns := testNS.String()
	var fns map[string]taskFunc
	if tasks != nil {
		fns = tasks(store)
	}
	queue := startWorkers(t, c, s, &Activities{Load: store, Index: store}, ns, fns)
	return &devRun{t: t, c: c, store: store, ns: ns, queue: queue}
}

func (d *devRun) start() client.WorkflowRun {
	d.t.Helper()
	runID := uuid.New()
	wr, err := d.c.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: runs.WorkflowID(runID), TaskQueue: d.queue,
	}, runs.WorkflowName, runs.WorkflowInput{NamespaceID: d.ns, RunID: runID.String(), JobVersionID: testVersion.String()})
	if err != nil {
		d.t.Fatalf("start workflow: %v", err)
	}
	return wr
}

// waitEvent waits until the store has logged event e.
func (d *devRun) waitEvent(e string) {
	d.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		d.store.mu.Lock()
		found := slices.Contains(d.store.events, e)
		d.store.mu.Unlock()
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.t.Fatalf("event %q never happened", e)
}

func (d *devRun) wait(wr client.WorkflowRun) error {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var res RunResult
	return wr.Get(ctx, &res)
}

// record writes the workflow's history to testdata/histories/<name>.json
// when AJS_RECORD_HISTORIES=1.
func (d *devRun) record(name string, wr client.WorkflowRun) {
	d.t.Helper()
	if !*recordHistories && os.Getenv("AJS_RECORD_HISTORIES") != "1" {
		return
	}
	it := d.c.GetWorkflowHistory(context.Background(), wr.GetID(), wr.GetRunID(), false,
		enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	h := &historypb.History{}
	for it.HasNext() {
		e, err := it.Next()
		if err != nil {
			d.t.Fatalf("history: %v", err)
		}
		h.Events = append(h.Events, e)
	}
	data, err := protojson.MarshalOptions{Multiline: true, Indent: "  "}.Marshal(h)
	if err != nil {
		d.t.Fatal(err)
	}
	// Sticky task queue names embed the host name; replay does not use them.
	if host, err := os.Hostname(); err == nil && host != "" {
		data = bytes.ReplaceAll(data, []byte(host), []byte("ajs-test-host"))
	}
	if err := os.MkdirAll(historiesDir, 0o750); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(historiesDir, name+".json"), append(data, '\n'), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// ---- shutdown waits for activities ------------------------------------------------

func TestDevServerShutdownWaitsForActivities(t *testing.T) {
	cases := []struct {
		name    string
		spec    func() *ajsv1.JobSpec
		cancel  bool
		status  string
		history string
	}{
		{
			name: "cancel",
			spec: func() *ajsv1.JobSpec {
				return spec("cancel", []*ajsv1.TaskSpec{longTask("long"), pyTask("after")}, edge("long", "after"))
			},
			cancel:  true,
			status:  runs.StatusCancelled,
			history: "cancel",
		},
		{
			name: "run timeout",
			spec: func() *ajsv1.JobSpec {
				s := spec("deadline", []*ajsv1.TaskSpec{longTask("long"), pyTask("after")}, edge("long", "after"))
				s.RunTimeout = durationpb.New(2 * time.Second)
				return s
			},
			status:  runs.StatusFailed,
			history: "run_timeout",
		},
		{
			name: "required task failure",
			spec: func() *ajsv1.JobSpec {
				return spec("failure", []*ajsv1.TaskSpec{pyTask("broken", retry(1, 0)), longTask("long")})
			},
			status:  runs.StatusFailed,
			history: "required_failure",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newDevRun(t, tc.spec(), func(s *fakeStore) map[string]taskFunc {
				return map[string]taskFunc{
					"long": waitForCancel(s, "long"),
					"broken": func(context.Context, TaskInput) (map[string]any, error) {
						deadline := time.Now().Add(10 * time.Second)
						for time.Now().Before(deadline) { // fail once long is running
							s.mu.Lock()
							started := slices.Contains(s.events, "long started")
							s.mu.Unlock()
							if started {
								break
							}
							time.Sleep(10 * time.Millisecond)
						}
						return nil, retryable("boom")
					},
				}
			})
			wr := d.start()
			if tc.cancel {
				d.waitEvent("long started")
				if err := d.c.CancelWorkflow(context.Background(), wr.GetID(), ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := d.wait(wr); err == nil {
				t.Fatal("want the run to end with an error")
			}
			if f := d.store.final(); f.Status != tc.status {
				t.Fatalf("final status %q, want %q", f.Status, tc.status)
			}
			h := &harness{t: t, store: d.store}
			wantBefore(t, h, "long saw cancel", "long returned")
			wantBefore(t, h, "long returned", "run "+tc.status)
			if rows := d.store.rows(); rows["long#1"] != "cancelled" {
				t.Fatalf("rows %v", rows)
			}
			d.record(tc.history, wr)
		})
	}
}

// ---- graph shapes, recorded for the replay tests ------------------------------------

func TestDevServerGraphShapes(t *testing.T) {
	type tc struct {
		name   string
		spec   func() *ajsv1.JobSpec
		tasks  func(*fakeStore) map[string]taskFunc
		wantOK bool
		// check, when set, checks the store after the run.
		check func(*testing.T, *fakeStore)
	}
	flaky := func(failures int) func(*fakeStore) map[string]taskFunc {
		return func(*fakeStore) map[string]taskFunc {
			var mu sync.Mutex
			n := 0
			return map[string]taskFunc{"flaky": func(context.Context, TaskInput) (map[string]any, error) {
				mu.Lock()
				defer mu.Unlock()
				n++
				if n <= failures {
					return nil, retryable("try again")
				}
				return nil, nil
			}}
		}
	}
	cases := []tc{
		{
			name: "linear",
			spec: func() *ajsv1.JobSpec {
				return spec("linear", []*ajsv1.TaskSpec{
					pyTask("fetch", fromInput("ticket", "ticket"), withOutputs("text")),
					pyTask("summarize", fromOutput("text", "fetch", "text"), withOutputs("summary")),
					pyTask("store", fromOutput("summary", "summarize", "summary")),
				}, edge("fetch", "summarize"), edge("summarize", "store"))
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{
					"fetch":     succeed(map[string]any{"text": "hello"}),
					"summarize": succeed(map[string]any{"summary": "hi"}),
				}
			},
			wantOK: true,
		},
		{
			name: "fan_out_in",
			spec: func() *ajsv1.JobSpec {
				return spec("fan", []*ajsv1.TaskSpec{
					pyTask("list", withOutputs("urls")),
					pyTask("fetch", fanOutOver("list", "urls", "url", 2), withOutputs("size")),
					pyTask("total", fromOutput("sizes", "fetch", "size")),
				}, edge("list", "fetch"), edge("fetch", "total"))
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{
					"list": succeed(map[string]any{"urls": []any{"a", "bb", "ccc"}}),
					"fetch": func(_ context.Context, in TaskInput) (map[string]any, error) {
						return map[string]any{"size": len(fmt.Sprint(in.Args["url"]))}, nil
					},
				}
			},
			wantOK: true,
		},
		{
			name: "conditional",
			spec: func() *ajsv1.JobSpec {
				return spec("cond", []*ajsv1.TaskSpec{
					pyTask("classify", withOutputs("category")), pyTask("answer"), pyTask("open_issue"),
				},
					condEdge("classify", "answer", "category", ajsv1.ConditionOp_CONDITION_OP_IN, []any{"question"}),
					condEdge("classify", "open_issue", "category", ajsv1.ConditionOp_CONDITION_OP_EQUALS, "bug"),
				)
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{"classify": succeed(map[string]any{"category": "bug"})}
			},
			wantOK: true,
		},
		{
			name: "retry_then_success",
			spec: func() *ajsv1.JobSpec {
				return spec("retry", []*ajsv1.TaskSpec{pyTask("flaky", retry(3, 100*time.Millisecond))})
			},
			tasks:  flaky(2),
			wantOK: true,
		},
		{
			name: "retry_then_failure",
			spec: func() *ajsv1.JobSpec {
				return spec("retry", []*ajsv1.TaskSpec{pyTask("flaky", retry(2, 100*time.Millisecond)), pyTask("after")}, edge("flaky", "after"))
			},
			tasks: flaky(100),
		},
		{
			name: "task_timeout",
			spec: func() *ajsv1.JobSpec {
				return spec("timeout", []*ajsv1.TaskSpec{pyTask("slow", retry(1, 0), timeouts(time.Second, 0))})
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{"slow": func(ctx context.Context, _ TaskInput) (map[string]any, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}}
			},
		},
		{
			// A retry from a task: fetch is reused, summarize and store run.
			name: "retry_from_task",
			spec: func() *ajsv1.JobSpec {
				return spec("retry-from", []*ajsv1.TaskSpec{
					pyTask("fetch", fromInput("ticket", "ticket"), withOutputs("text")),
					pyTask("summarize", fromOutput("text", "fetch", "text"), withOutputs("summary")),
					pyTask("store", fromOutput("summary", "summarize", "summary")),
				}, edge("fetch", "summarize"), edge("summarize", "store"))
			},
			tasks: func(s *fakeStore) map[string]taskFunc {
				s.reuse = []byte(`{"from_run_id":"` + sourceRun.String() + `","from_task_id":"summarize",` +
					`"tasks":{"fetch":{"outputs":{"text":"reused"}}}}`)
				return map[string]taskFunc{
					"fetch":     func(context.Context, TaskInput) (map[string]any, error) { panic("fetch is reused") },
					"summarize": succeed(map[string]any{"summary": "hi"}),
				}
			},
			wantOK: true,
		},
		{
			name: "optional_failure",
			spec: func() *ajsv1.JobSpec {
				return spec("opt", []*ajsv1.TaskSpec{pyTask("enrich", optional, retry(1, 0)), pyTask("use"), pyTask("other")}, edge("enrich", "use"))
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{"enrich": func(context.Context, TaskInput) (map[string]any, error) {
					return nil, retryable("down")
				}}
			},
			wantOK: true,
		},
		{
			// A run past its late_after: flagged while its task runs, and
			// it still succeeds.
			name: "late_run",
			spec: func() *ajsv1.JobSpec {
				s := spec("late", []*ajsv1.TaskSpec{pyTask("slow")})
				s.LateAfter = durationpb.New(time.Second)
				return s
			},
			tasks: func(*fakeStore) map[string]taskFunc {
				return map[string]taskFunc{"slow": func(context.Context, TaskInput) (map[string]any, error) {
					time.Sleep(3 * time.Second)
					return nil, nil
				}}
			},
			wantOK: true,
			check: func(t *testing.T, s *fakeStore) {
				s.mu.Lock()
				late, started := slices.Clone(s.late), len(s.started)
				s.mu.Unlock()
				if len(late) != 1 || started != 1 {
					t.Fatalf("late writes %+v, started %d, want one late write", late, started)
				}
				if f := s.final(); f.Status != runs.StatusSucceeded || f.FinishedAt.Before(late[0].LateAt) {
					t.Fatalf("final %+v, late at %v", f, late[0].LateAt)
				}
				wantBefore(t, &harness{t: t, store: s}, "run late", "run succeeded")
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDevRun(t, c.spec(), c.tasks)
			wr := d.start()
			err := d.wait(wr)
			if c.wantOK && err != nil {
				t.Fatalf("run failed: %v", err)
			}
			if !c.wantOK && err == nil {
				t.Fatal("want the run to fail")
			}
			if c.check != nil {
				c.check(t, d.store)
			}
			d.record(c.name, wr)
		})
	}
}

// TestDevServerReuseSnapshotOfClosedRun queries a finished run: Temporal
// replays its history on the worker, so the snapshot RetryRun reads is the
// workflow's own state, not the index. It goes through the launcher the
// API uses.
func TestDevServerReuseSnapshotOfClosedRun(t *testing.T) {
	d := newDevRun(t, spec("snap", []*ajsv1.TaskSpec{
		pyTask("fetch", withOutputs("text")),
		pyTask("summarize", fromOutput("text", "fetch", "text")),
	}, edge("fetch", "summarize")), func(*fakeStore) map[string]taskFunc {
		return map[string]taskFunc{
			"fetch": succeed(map[string]any{"text": "hello"}),
			"summarize": func(context.Context, TaskInput) (map[string]any, error) {
				return nil, temporal.NewNonRetryableApplicationError("boom", "ValueError", nil)
			},
		}
	})
	wr := d.start()
	if err := d.wait(wr); err == nil {
		t.Fatal("want the run to fail")
	}
	l := runs.NewTemporalLauncher(d.c, d.queue)
	snap, err := l.ReuseSnapshot(context.Background(), wr.GetID(), wr.GetRunID())
	if err != nil {
		t.Fatalf("query closed run: %v", err)
	}
	if f := snap.Tasks["fetch"]; f.State != "succeeded" || f.Outputs["text"] != "hello" {
		t.Fatalf("fetch = %+v", f)
	}
	if s := snap.Tasks["summarize"]; s.State != "failed" || s.Outputs != nil {
		t.Fatalf("summarize = %+v", s)
	}
	if _, err := l.ReuseSnapshot(context.Background(), "run-"+uuid.NewString(), ""); !errors.Is(err, runs.ErrSnapshotUnavailable) {
		t.Fatalf("missing workflow: err = %v", err)
	}
}

// TestDevServerSummarizeFailure runs the summary workflow through the
// launcher the API uses, with a Go stand-in for the Python explainer, and
// records its replay history.
func TestDevServerSummarizeFailure(t *testing.T) {
	c := temporalClient(t)
	queue := "orch-" + uuid.NewString()
	ow := worker.New(c, queue, worker.Options{})
	Register(ow, &Activities{})
	if err := ow.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ow.Stop)
	explainQueue := "explain-" + uuid.NewString()
	ew := worker.New(c, explainQueue, worker.Options{})
	calls := 0
	ew.RegisterActivityWithOptions(func(_ context.Context, in runs.SummarizeActivityInput) (runs.SummarizeResult, error) {
		calls++
		return runs.SummarizeResult{Text: "fetch was rate limited", Provider: "stub", Model: "stub", InputTokens: int64(len(in.Explanation))}, nil
	}, activity.RegisterOptions{Name: runs.SummarizeActivityName})
	if err := ew.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ew.Stop)

	l := runs.NewTemporalLauncher(c, queue)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	id := "explain-summary:" + uuid.NewString()
	in := runs.SummarizeInput{TaskQueue: explainQueue, Explanation: `{"summary":"synthetic"}`}
	res, err := l.SummarizeFailure(ctx, id, in)
	if err != nil || res.Text != "fetch was rate limited" {
		t.Fatalf("summary = %+v, err %v", res, err)
	}
	// The same explanation again reads the finished workflow: no new call.
	again, err := l.SummarizeFailure(ctx, id, in)
	if err != nil || again.Text != res.Text || calls != 1 {
		t.Fatalf("again = %+v, err %v, calls %d", again, err, calls)
	}
	(&devRun{t: t, c: c}).record("summarize_failure", c.GetWorkflow(ctx, id, ""))
}

// ---- wiring: runs.Service starts and cancels RunJob -----------------------------------

func TestDevServerStartAndCancelThroughRunService(t *testing.T) {
	c := temporalClient(t)
	s := spec("wired-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{
		pyTask("first", fromInput("ticket", "ticket"), withOutputs("text")),
		longTask("second"),
	}, edge("first", "second"))
	p := newPG(t, s)
	log := &fakeStore{}
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q}, p.ns.String(), map[string]taskFunc{
		"first": func(_ context.Context, in TaskInput) (map[string]any, error) {
			return map[string]any{"text": in.Args["ticket"]}, nil
		},
		"second": waitForCancel(log, "second"),
	})

	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	ctx := context.Background()
	runID := p.newRun(t, map[string]any{"ticket": "synthetic"})
	if err := svc.Launch(ctx, p.ns, runID, p.version); err != nil { // what StartRun calls
		t.Fatalf("launch: %v", err)
	}
	(&devRun{t: t, store: log}).waitEvent("second started")
	if r := p.run(t, runID); r.Status != runs.StatusRunning || !r.TemporalRunID.Valid {
		t.Fatalf("after start: status %s, temporal run %v", r.Status, r.TemporalRunID)
	}
	if err := svc.Cancel(ctx, p.ns, runID); err != nil { // what CancelRun calls
		t.Fatalf("cancel: %v", err)
	}
	wr := c.GetWorkflow(ctx, runs.WorkflowID(runID), "")
	var res RunResult
	wantCanceled(t, wr.Get(ctx, &res))
	r := p.run(t, runID)
	if r.Status != runs.StatusCancelled || !r.FinishedAt.Valid {
		t.Fatalf("after cancel: status %s, finished %v", r.Status, r.FinishedAt)
	}
	rows := p.taskRows(t, runID)
	if rows["first#1"] != "succeeded" || rows["second#1"] != "cancelled" {
		t.Fatalf("task rows %v", rows)
	}
}

func TestDevServerRunSucceedsThroughRunService(t *testing.T) {
	c := temporalClient(t)
	s := spec("wired-ok-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{
		pyTask("a", withOutputs("n")), pyTask("b", fromOutput("n", "a", "n")),
	}, edge("a", "b"))
	p := newPG(t, s)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q}, p.ns.String(), map[string]taskFunc{"a": succeed(map[string]any{"n": 1})})
	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	ctx := context.Background()
	runID := p.newRun(t, map[string]any{})
	if err := svc.Launch(ctx, p.ns, runID, p.version); err != nil {
		t.Fatal(err)
	}
	var res RunResult
	if err := c.GetWorkflow(ctx, runs.WorkflowID(runID), "").Get(ctx, &res); err != nil {
		t.Fatal(err)
	}
	r := p.run(t, runID)
	if r.Status != runs.StatusSucceeded || !r.StartedAt.Valid || !r.FinishedAt.Valid || r.Error.Valid {
		t.Fatalf("run %+v", r)
	}
	rows := p.taskRows(t, runID)
	if rows["a#1"] != "succeeded" || rows["b#1"] != "succeeded" {
		t.Fatalf("task rows %v", rows)
	}
}
