package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Synthetic ids used across tests.
var (
	testNS      = uuid.MustParse("00000000-0000-4000-8000-000000000001")
	testRun     = uuid.MustParse("00000000-0000-4000-8000-000000000002")
	testVersion = uuid.MustParse("00000000-0000-4000-8000-000000000003")
)

// fakeStore is an in-memory LoadStore and IndexStore. It records every index
// write and keeps a shared event log so tests can check ordering.
type fakeStore struct {
	mu       sync.Mutex
	spec     []byte
	inputs   []byte
	reuse    []byte
	jobName  string
	loadErrs int // GetRun fails this many times first
	loadWait bool
	startErr error
	// skipErr fails every write of a skipped row for task skipErrTask, so
	// the index local activity retries (1s, then 2s of workflow time).
	skipErr     error
	skipErrTask string

	started  []db.OrchestratorMarkRunRunningParams
	finished []db.OrchestratorFinishRunParams
	attempts []db.UpsertTaskRunParams
	events   []string

	approvals   map[string]db.UpsertApprovalParams
	approvalLog []string

	// Event waits: the rows written, the write log, and what lookups find.
	eventWaits   map[string]db.UpsertEventWaitParams
	eventWaitLog []string
	eventWaitErr error
	storedEvent  *db.JobEvent
	findErr      error
	lookups      []db.FindJobEventParams

	// What OrchestratorFinishRun returns for the first terminal write of a
	// run; later writes return no row, like the query.
	trigger     string
	startedAt   time.Time
	finishedIDs map[uuid.UUID]bool

	// late records every late write; lateIDs the runs already flagged.
	late    []db.OrchestratorMarkRunLateParams
	lateIDs map[uuid.UUID]bool
}

func (f *fakeStore) log(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *fakeStore) GetRun(ctx context.Context, arg db.GetRunParams) (db.GetRunRow, error) {
	f.mu.Lock()
	fail := f.loadErrs > 0
	if fail {
		f.loadErrs--
	}
	wait := f.loadWait
	f.mu.Unlock()
	if wait {
		<-ctx.Done()
		return db.GetRunRow{}, ctx.Err()
	}
	if fail {
		return db.GetRunRow{}, errors.New("database unavailable")
	}
	return db.GetRunRow{
		ID: arg.ID, NamespaceID: arg.NamespaceID, JobVersionID: testVersion,
		Inputs: f.inputs, JobName: f.jobName, Reuse: f.reuse,
	}, nil
}

func (f *fakeStore) GetJobVersionByID(_ context.Context, arg db.GetJobVersionByIDParams) (db.JobVersion, error) {
	return db.JobVersion{ID: arg.ID, NamespaceID: arg.NamespaceID, Spec: f.spec}, nil
}

func (f *fakeStore) OrchestratorMarkRunRunning(_ context.Context, arg db.OrchestratorMarkRunRunningParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return 0, f.startErr
	}
	f.started = append(f.started, arg)
	f.events = append(f.events, "run started")
	return 1, nil
}

// OrchestratorMarkRunLate flags a run once, and never one already over,
// like the query.
func (f *fakeStore) OrchestratorMarkRunLate(_ context.Context, arg db.OrchestratorMarkRunLateParams) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.late = append(f.late, arg)
	if f.lateIDs[arg.ID] || f.finishedIDs[arg.ID] {
		return "", pgx.ErrNoRows
	}
	if f.lateIDs == nil {
		f.lateIDs = map[uuid.UUID]bool{}
	}
	f.lateIDs[arg.ID] = true
	f.events = append(f.events, "run late")
	return f.trigger, nil
}

func (f *fakeStore) OrchestratorFinishRun(_ context.Context, arg db.OrchestratorFinishRunParams) (db.OrchestratorFinishRunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finished = append(f.finished, arg)
	f.events = append(f.events, "run "+arg.Status)
	if f.finishedIDs[arg.ID] {
		return db.OrchestratorFinishRunRow{}, pgx.ErrNoRows
	}
	if f.finishedIDs == nil {
		f.finishedIDs = map[uuid.UUID]bool{}
	}
	f.finishedIDs[arg.ID] = true
	started := f.startedAt
	if started.IsZero() {
		started = arg.FinishedAt
	}
	return db.OrchestratorFinishRunRow{
		StartedAt:   pgtype.Timestamptz{Time: started, Valid: true},
		FinishedAt:  pgtype.Timestamptz{Time: arg.FinishedAt, Valid: true},
		TriggeredBy: f.trigger,
	}, nil
}

// fakeScheduledStore is a ScheduledRunStore whose FinishScheduledRun ends a
// run once, as the query does.
type fakeScheduledStore struct {
	mu       sync.Mutex
	finished map[uuid.UUID]bool
}

func (f *fakeScheduledStore) ScheduledVersionJobDeleted(context.Context, db.ScheduledVersionJobDeletedParams) (bool, error) {
	return false, nil
}

func (f *fakeScheduledStore) InsertScheduledRun(context.Context, db.InsertScheduledRunParams) (int64, error) {
	return 1, nil
}

func (f *fakeScheduledStore) GetRun(context.Context, db.GetRunParams) (db.GetRunRow, error) {
	return db.GetRunRow{}, pgx.ErrNoRows
}

func (f *fakeScheduledStore) FinishScheduledRun(_ context.Context, arg db.FinishScheduledRunParams) (db.FinishScheduledRunRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finished[arg.ID] {
		return db.FinishScheduledRunRow{}, pgx.ErrNoRows
	}
	if f.finished == nil {
		f.finished = map[uuid.UUID]bool{}
	}
	f.finished[arg.ID] = true
	at := pgtype.Timestamptz{Time: arg.FinishedAt, Valid: true}
	return db.FinishScheduledRunRow{StartedAt: at, FinishedAt: at, TriggeredBy: "schedule"}, nil
}

func (f *fakeStore) UpsertTaskRun(_ context.Context, arg db.UpsertTaskRunParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.skipErr != nil && arg.Status == "skipped" && arg.TaskID == f.skipErrTask {
		return 0, f.skipErr
	}
	// Like the query: a row already terminal is not changed again.
	for _, prev := range f.attempts {
		if prev.RunID == arg.RunID && prev.TaskID == arg.TaskID && prev.Attempt == arg.Attempt &&
			prev.Status != "pending" && prev.Status != "running" && prev.Status != "waiting" {
			f.attempts = append(f.attempts, arg)
			return 0, nil
		}
	}
	f.attempts = append(f.attempts, arg)
	return 1, nil
}

// UpsertApproval keeps the first non-waiting outcome, like the real query.
func (f *fakeStore) UpsertApproval(_ context.Context, arg db.UpsertApprovalParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.approvals == nil {
		f.approvals = map[string]db.UpsertApprovalParams{}
	}
	if cur, ok := f.approvals[arg.TaskID]; ok && cur.Status != "waiting" {
		return nil
	}
	f.approvals[arg.TaskID] = arg
	f.approvalLog = append(f.approvalLog, arg.TaskID+"="+arg.Status)
	return nil
}

// UpsertEventWait keeps the first ended status, like the real query.
func (f *fakeStore) UpsertEventWait(_ context.Context, arg db.UpsertEventWaitParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.eventWaitErr != nil {
		return f.eventWaitErr
	}
	if f.eventWaits == nil {
		f.eventWaits = map[string]db.UpsertEventWaitParams{}
	}
	if cur, ok := f.eventWaits[arg.TaskID]; ok && cur.Status != "waiting" {
		return nil
	}
	f.eventWaits[arg.TaskID] = arg
	f.eventWaitLog = append(f.eventWaitLog, arg.TaskID+"="+arg.Status)
	return nil
}

// FindJobEvent returns storedEvent when it is in the window, else no row.
func (f *fakeStore) FindJobEvent(_ context.Context, arg db.FindJobEventParams) (db.JobEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, arg)
	if f.findErr != nil {
		return db.JobEvent{}, f.findErr
	}
	e := f.storedEvent
	if e == nil || e.Name != arg.Name || e.ReceivedAt.Before(arg.Since) {
		return db.JobEvent{}, pgx.ErrNoRows
	}
	return *e, nil
}

func (f *fakeStore) eventWait(taskID string) db.UpsertEventWaitParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.eventWaits[taskID]
}

func (f *fakeStore) approval(taskID string) db.UpsertApprovalParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.approvals[taskID]
}

// rows returns the final status of each (task, attempt), e.g. "a#1=failed".
func (f *fakeStore) rows() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, a := range f.attempts {
		out[fmt.Sprintf("%s#%d", a.TaskID, a.Attempt)] = a.Status
	}
	return out
}

func (f *fakeStore) attemptRows(taskID string) []db.UpsertTaskRunParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	byAttempt := map[int32]db.UpsertTaskRunParams{}
	for _, a := range f.attempts {
		if a.TaskID == taskID {
			byAttempt[a.Attempt] = a
		}
	}
	out := make([]db.UpsertTaskRunParams, 0, len(byAttempt))
	for _, a := range byAttempt {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Attempt < out[j].Attempt })
	return out
}

func (f *fakeStore) final() db.OrchestratorFinishRunParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.finished) != 1 {
		panic(fmt.Sprintf("want one final index write, got %d", len(f.finished)))
	}
	return f.finished[0]
}

// taskFunc is a fake Python task.
type taskFunc func(ctx context.Context, in TaskInput) (map[string]any, error)

// calls records the task activities that ran.
type calls struct {
	mu   sync.Mutex
	list []TaskInput
	q    []string
}

func (c *calls) add(ctx context.Context, in TaskInput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, in)
	c.q = append(c.q, activity.GetInfo(ctx).TaskQueue)
}

func (c *calls) of(taskID string) []TaskInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []TaskInput
	for _, in := range c.list {
		if in.TaskID == taskID {
			out = append(out, in)
		}
	}
	return out
}

type harness struct {
	t     *testing.T
	env   *testsuite.TestWorkflowEnvironment
	store *fakeStore
	calls *calls
	// tasks are looked up when an activity runs, so tests may add behaviours
	// that need the harness after newHarness returns.
	tasks map[string]taskFunc
	// trigger is the workflow input's trigger ("schedule" for a run a
	// Temporal Schedule started); empty for the others.
	trigger string
}

func newHarness(t *testing.T, spec *ajsv1.JobSpec, tasks map[string]taskFunc) *harness {
	t.Helper()
	return newHarnessWithConfig(t, spec, tasks, Config{})
}

func newHarnessWithConfig(t *testing.T, spec *ajsv1.JobSpec, tasks map[string]taskFunc, cfg Config) *harness {
	t.Helper()
	data, err := protojson.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{spec: data, inputs: []byte(`{"ticket":"synthetic"}`), jobName: spec.GetName()}
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	Register(env, &Activities{Load: store, Index: store, Config: cfg})
	h := &harness{t: t, env: env, store: store, calls: &calls{}, tasks: map[string]taskFunc{}}
	for id, fn := range tasks {
		h.tasks[id] = fn
	}
	for _, task := range spec.GetTasks() {
		if task.GetFunction() == "" {
			continue
		}
		id := task.GetId()
		env.RegisterActivityWithOptions(func(ctx context.Context, in TaskInput) (map[string]any, error) {
			h.calls.add(ctx, in)
			fn := h.tasks[id]
			if fn == nil {
				return nil, nil
			}
			return fn(ctx, in)
		}, activity.RegisterOptions{Name: task.GetFunction()})
	}
	return h
}

func (h *harness) run() (RunResult, error) {
	h.t.Helper()
	h.env.ExecuteWorkflow(RunJob, runs.WorkflowInput{
		NamespaceID: testNS.String(), RunID: testRun.String(), JobVersionID: testVersion.String(), Trigger: h.trigger,
	})
	if !h.env.IsWorkflowCompleted() {
		h.t.Fatal("workflow did not complete")
	}
	var res RunResult
	err := h.env.GetWorkflowError()
	if err == nil {
		if gerr := h.env.GetWorkflowResult(&res); gerr != nil {
			h.t.Fatal(gerr)
		}
	}
	return res, err
}

// ---- spec builders -----------------------------------------------------------

func spec(name string, tasks []*ajsv1.TaskSpec, edges ...*ajsv1.Edge) *ajsv1.JobSpec {
	return &ajsv1.JobSpec{SpecFormat: 1, Name: name, Tasks: tasks, Edges: edges}
}

func pyTask(id string, opts ...func(*ajsv1.TaskSpec)) *ajsv1.TaskSpec {
	t := &ajsv1.TaskSpec{
		Id: id, Kind: ajsv1.TaskKind_TASK_KIND_PYTHON, Function: "jobs:" + id,
		Inputs: map[string]*ajsv1.InputBinding{},
	}
	for _, o := range opts {
		o(t)
	}
	return t
}

func withOutputs(names ...string) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		for _, n := range names {
			t.Outputs = append(t.Outputs, &ajsv1.TaskOutput{Name: n})
		}
	}
}

func fromOutput(param, task, output string) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		t.Inputs[param] = &ajsv1.InputBinding{Source: &ajsv1.InputBinding_TaskOutput{
			TaskOutput: &ajsv1.TaskOutputRef{Task: task, Output: output},
		}}
	}
}

func fromInput(param, field string) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		t.Inputs[param] = &ajsv1.InputBinding{Source: &ajsv1.InputBinding_JobInput{
			JobInput: &ajsv1.JobInputRef{Field: field},
		}}
	}
}

func literal(param string, v any) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		val, err := structpb.NewValue(v)
		if err != nil {
			panic(err)
		}
		t.Inputs[param] = &ajsv1.InputBinding{Source: &ajsv1.InputBinding_Literal{Literal: val}}
	}
}

func fanOutOver(task, output, item string, maxParallel uint32) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		t.FanOut = &ajsv1.FanOut{
			Items: &ajsv1.InputBinding{Source: &ajsv1.InputBinding_TaskOutput{
				TaskOutput: &ajsv1.TaskOutputRef{Task: task, Output: output},
			}},
			ItemInput:   item,
			MaxParallel: maxParallel,
		}
		t.Inputs[item] = &ajsv1.InputBinding{Source: &ajsv1.InputBinding_Item{Item: &ajsv1.FanOutItem{}}}
	}
}

func retry(maxAttempts uint32, initial time.Duration, nonRetryable ...string) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		t.Retry = &ajsv1.RetryPolicy{MaximumAttempts: maxAttempts, NonRetryableErrors: nonRetryable}
		if initial > 0 {
			t.Retry.InitialInterval = durationpb.New(initial)
		}
	}
}

func timeouts(startToClose, heartbeat time.Duration) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) {
		t.Timeouts = &ajsv1.Timeouts{StartToClose: durationpb.New(startToClose)}
		if heartbeat > 0 {
			t.Timeouts.Heartbeat = durationpb.New(heartbeat)
		}
	}
}

func optional(t *ajsv1.TaskSpec) { t.Optional = true }

func idempotency(mode ajsv1.IdempotencyMode, key string) func(*ajsv1.TaskSpec) {
	return func(t *ajsv1.TaskSpec) { t.Idempotency = &ajsv1.Idempotency{Mode: mode, Key: key} }
}

func edge(from, to string) *ajsv1.Edge { return &ajsv1.Edge{From: from, To: to} }

func condEdge(from, to, output string, op ajsv1.ConditionOp, v any) *ajsv1.Edge {
	c := &ajsv1.Condition{Output: output, Op: op}
	if v != nil {
		val, err := structpb.NewValue(v)
		if err != nil {
			panic(err)
		}
		c.Value = val
	}
	return &ajsv1.Edge{From: from, To: to, Condition: c}
}

// ---- fake task behaviours -----------------------------------------------------

func succeed(out map[string]any) taskFunc {
	return func(context.Context, TaskInput) (map[string]any, error) { return out, nil }
}

// waitForCancel heartbeats until the activity is cancelled, then logs that it
// saw the cancel, waits a little (cleanup) and logs that it returned.
func waitForCancel(store *fakeStore, name string) taskFunc {
	return func(ctx context.Context, _ TaskInput) (map[string]any, error) {
		store.log(name + " started")
		for {
			activity.RecordHeartbeat(ctx)
			select {
			case <-ctx.Done():
				store.log(name + " saw cancel")
				time.Sleep(50 * time.Millisecond)
				store.log(name + " returned")
				return nil, ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}
