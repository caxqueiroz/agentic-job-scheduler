package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Error types of the failures RunJob itself raises.
const (
	ErrTypeRunFailed       = "RunFailed"
	ErrTypeUnsupportedKind = "UnsupportedTaskKind"
	ErrTypeBinding         = "InputBindingError"
	ErrTypeIdempotencyKey  = "IdempotencyKeyError"
	ErrTypeInvalidResult   = "InvalidTaskResult"
)

// Task-run statuses written to the index.
const (
	taskRunning   = "running"
	taskSucceeded = "succeeded"
	taskFailed    = "failed"
	taskCancelled = "cancelled"
	taskSkipped   = "skipped"
)

// TaskInput is the argument of every task activity. The activity type is
// the task's function ("module:qualname"); it returns a JSON object of the
// task's outputs.
type TaskInput struct {
	NamespaceID  string `json:"namespace_id"`
	RunID        string `json:"run_id"`
	JobVersionID string `json:"job_version_id"`
	TaskID       string `json:"task_id"`
	// ItemIndex is the fan-out item, or null when the task does not fan out.
	ItemIndex *int           `json:"item_index"`
	Attempt   int            `json:"attempt"`
	Kind      string         `json:"kind"`
	Function  string         `json:"function"`
	Config    map[string]any `json:"config,omitempty"`
	Args      map[string]any `json:"args"`
	// IdempotencyMode is "idempotent", "not_idempotent" or "keyed".
	IdempotencyMode string `json:"idempotency_mode"`
	// IdempotencyKey is the resolved key of a keyed task: the same on every
	// attempt, distinct per fan-out item.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// OutputSchema is the JSON Schema of the task's outputs object, sent to
	// llm and tool tasks so the worker can validate structured output.
	OutputSchema map[string]any `json:"output_schema,omitempty"`
}

// OutputSchema is the JSON Schema of t's outputs: config.output_schema when
// the task sets one, else an object of its declared outputs, all required.
// It is nil when the task declares neither.
func OutputSchema(t *ajsv1.TaskSpec) map[string]any {
	if s, ok := t.GetConfig().AsMap()["output_schema"].(map[string]any); ok {
		return s
	}
	if len(t.GetOutputs()) == 0 {
		return nil
	}
	props := map[string]any{}
	required := make([]any, 0, len(t.GetOutputs()))
	for _, o := range t.GetOutputs() {
		schema := map[string]any{}
		if o.GetSchema() != nil {
			schema = o.GetSchema().AsMap()
		}
		props[o.GetName()] = schema
		required = append(required, o.GetName())
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

// RunResult is the result of a RunJob workflow.
type RunResult struct {
	Status string            `json:"status"`
	Tasks  map[string]string `json:"tasks,omitempty"`
}

var (
	loadOptions = workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:        time.Second,
			BackoffCoefficient:     2,
			MaximumAttempts:        5,
			NonRetryableErrorTypes: []string{errTypeNotFound, errTypeInvalidRun},
		},
	}
	indexOptions = workflow.LocalActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2,
			MaximumAttempts:    3,
		},
	}
)

// RunJob executes a run's task graph. Registered as runs.WorkflowName.
func RunJob(ctx workflow.Context, in runs.WorkflowInput) (RunResult, error) {
	bg, _ := workflow.NewDisconnectedContext(ctx)
	r := &runner{in: in, bg: bg, fan: map[string]*taskRun{}, seenRequests: map[string]bool{}, seenEvents: map[string]bool{}}
	return r.run(ctx)
}

// taskRun tracks the items (one, unless the task fans out) of a started task.
type taskRun struct {
	fanOut    bool
	items     []any
	next      int
	running   int
	max       int
	outs      []map[string]any
	failed    bool
	cancelled bool
	err       error
}

// itemResult is what a task coroutine reports when it is done.
type itemResult struct {
	taskID    string
	index     int
	outputs   map[string]any
	err       error
	cancelled bool
}

type runner struct {
	in     runs.WorkflowInput
	bg     workflow.Context // disconnected: index writes and draining survive a cancel
	loaded LoadRunResult
	inputs map[string]any
	g      *Graph

	graphCtx    workflow.Context
	cancelGraph workflow.CancelFunc
	results     workflow.Channel
	inflight    int
	fan         map[string]*taskRun

	failure      string
	shuttingDown bool
	scheduling   bool

	ctx      workflow.Context // the workflow's own context: cancelled by CancelRun
	deadline workflow.Future  // run timeout timer, nil without a timeout
	timeout  time.Duration

	// Approval tasks waiting for a decision, in start order, and the
	// request ids of decisions already seen.
	approvals    workflow.ReceiveChannel
	waiting      []*approvalWait
	seenRequests map[string]bool

	// Event tasks waiting for their event, in start order, and the ids of
	// events already delivered.
	events     workflow.ReceiveChannel
	eventWaits []*eventWait
	seenEvents map[string]bool

	// The run's due time (zero when the job has no late_after or the run
	// started before late runs existed), its timer (nil once handled) and
	// whether the run was flagged late.
	lateDue    time.Time
	lateTimer  workflow.Future
	markedLate bool
}

func (r *runner) run(ctx workflow.Context) (RunResult, error) {
	start := workflow.GetInfo(ctx).WorkflowStartTime

	lctx := workflow.WithActivityOptions(ctx, loadOptions)
	if r.in.RunID == "" {
		if res, done, err := r.createScheduledRun(ctx); done {
			return res, err
		}
	}
	err := workflow.ExecuteActivity(lctx, ActivityLoadRun, LoadRunInput{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, JobVersionID: r.in.JobVersionID,
	}).Get(ctx, &r.loaded)
	if err != nil {
		if ctx.Err() != nil || isCanceled(err) {
			return r.finish(runs.StatusCancelled, "")
		}
		return r.finish(runs.StatusFailed, "load run: "+message(err))
	}
	spec, err := jobspec.Decode(r.loaded.Spec)
	if err != nil {
		return r.finish(runs.StatusFailed, "load run: "+err.Error())
	}
	if r.g, err = NewGraph(spec); err != nil {
		return r.finish(runs.StatusFailed, "load run: "+err.Error())
	}
	// A query handler adds no commands, so histories recorded before it
	// existed replay unchanged.
	if err := workflow.SetQueryHandler(ctx, QueryReuseSnapshot, r.reuseSnapshot); err != nil {
		workflow.GetLogger(ctx).Warn("register reuse snapshot query failed", "error", err)
	}
	if err := json.Unmarshal(r.loaded.Inputs, &r.inputs); err != nil || r.inputs == nil {
		return r.finish(runs.StatusFailed, "load run: run inputs are not a JSON object")
	}

	timeout := r.loaded.DefaultRunTimeout
	if spec.GetRunTimeout() != nil {
		timeout = spec.GetRunTimeout().AsDuration()
	}
	var remaining time.Duration
	if timeout > 0 {
		remaining = start.Add(timeout).Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return r.finish(runs.StatusFailed, timeoutMessage(timeout))
		}
	}
	if ctx.Err() != nil {
		return r.finish(runs.StatusCancelled, "")
	}
	// The deadline timer starts before the first index write, so a slow or
	// retrying write never extends the run's time or lets a task start late.
	r.graphCtx, r.cancelGraph = workflow.WithCancel(ctx)
	r.results = workflow.NewChannel(r.bg)
	r.approvals = workflow.GetSignalChannel(ctx, runs.ApprovalSignalName)
	// Getting a signal channel adds no commands, so older histories replay.
	r.events = workflow.GetSignalChannel(ctx, runs.EventSignalName)
	r.ctx, r.timeout = ctx, timeout
	if timeout > 0 {
		r.deadline = workflow.NewTimer(r.graphCtx, remaining)
	}
	r.local(r.bg, ActivityRunStarted, RunUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, At: workflow.Now(ctx),
	})
	r.setupLate(ctx, spec, start)
	// A retry from a task: settle the reused tasks before scheduling. Only
	// runs with reuse data take this path, so other histories are unchanged.
	if err := r.restoreReused(ctx); err != nil {
		return r.shutdown(runs.StatusFailed, "retry: "+err.Error())
	}

	r.schedule()
	for {
		// Index writes made while a result was handled may have taken a
		// while: a cancel or the deadline that arrived meanwhile wins over
		// starting more tasks or declaring success.
		if status, msg, stop := r.stopReason(); stop {
			return r.shutdown(status, msg)
		}
		if r.failure != "" {
			return r.shutdown(runs.StatusFailed, r.failure)
		}
		if r.inflight == 0 {
			for _, id := range r.g.Pending() {
				r.skip(id)
			}
			return r.finish(runs.StatusSucceeded, "")
		}
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(r.results, func(c workflow.ReceiveChannel, _ bool) {
			var res itemResult
			c.Receive(r.bg, &res)
			r.handle(res)
		})
		r.addApprovalCases(sel)
		r.addEventCases(sel)
		r.addLateCase(sel)
		if r.deadline != nil {
			sel.AddFuture(r.deadline, func(workflow.Future) {})
		}
		sel.AddReceive(ctx.Done(), func(workflow.ReceiveChannel, bool) {})
		sel.Select(r.bg)
	}
}

// createScheduledRun records the run of a workflow a Temporal Schedule
// started. The activity runs on the disconnected context: a cancel never
// interrupts an insert in flight, so once it returns the row exists and the
// normal path (LoadRun, then finish) indexes a cancel. When it fails, the
// row may still exist (a lost response, or an attempt still running), so
// the run is ended with an upsert under its derived ID, which a late insert
// cannot undo. done is true when the workflow must return res, err.
func (r *runner) createScheduledRun(ctx workflow.Context) (res RunResult, done bool, err error) {
	info := workflow.GetInfo(ctx)
	nsID, perr := uuid.Parse(r.in.NamespaceID)
	if perr != nil {
		msg := "create scheduled run: invalid namespace id"
		return RunResult{Status: runs.StatusFailed}, true, temporal.NewNonRetryableApplicationError(msg, ErrTypeRunFailed, nil)
	}
	r.in.RunID = ScheduledRunID(nsID, info.WorkflowExecution.ID).String()

	var created CreateScheduledRunResult
	cctx := workflow.WithActivityOptions(r.bg, loadOptions)
	cerr := workflow.ExecuteActivity(cctx, ActivityCreateScheduledRun, CreateScheduledRunInput{
		NamespaceID: r.in.NamespaceID, JobVersionID: r.in.JobVersionID,
	}).Get(r.bg, &created)
	if cerr == nil {
		r.in.RunID = created.RunID
		return RunResult{}, false, nil
	}

	status, msg := runs.StatusFailed, "create scheduled run: "+message(cerr)
	if ctx.Err() != nil || isCanceled(cerr) {
		status, msg = runs.StatusCancelled, ""
	}
	r.local(r.bg, ActivityScheduledRunFinished, ScheduledRunFinish{
		NamespaceID: r.in.NamespaceID, JobVersionID: r.in.JobVersionID, RunID: r.in.RunID,
		WorkflowID: info.WorkflowExecution.ID, TemporalRunID: info.WorkflowExecution.RunID,
		Status: status, Error: msg, At: workflow.Now(r.bg),
	})
	if status == runs.StatusCancelled {
		return RunResult{Status: status}, true, temporal.NewCanceledError()
	}
	return RunResult{Status: status}, true, temporal.NewNonRetryableApplicationError(msg, ErrTypeRunFailed, nil)
}

// stopReason reports whether the run must stop now: it was cancelled, or
// its deadline passed.
func (r *runner) stopReason() (status, msg string, stop bool) {
	switch {
	case r.ctx.Err() != nil:
		return runs.StatusCancelled, "", true
	case r.deadline != nil && r.deadline.IsReady():
		return runs.StatusFailed, timeoutMessage(r.timeout), true
	}
	return "", "", false
}

// schedule starts every ready task. Tasks that finish at once (an empty
// fan-out, a task that cannot start) may make more tasks ready.
//
// schedule is not reentrant: when a task completes while schedule runs,
// the nested call from complete returns at once and this loop picks up the
// newly ready tasks. A task is started only while it is still pending, so a
// stale ready list never starts it twice.
func (r *runner) schedule() {
	if r.scheduling {
		return
	}
	r.scheduling = true
	defer func() { r.scheduling = false }()
	for !r.shuttingDown && r.failure == "" {
		ready := r.g.Ready()
		if len(ready) == 0 {
			return
		}
		for _, id := range ready {
			if r.g.State(id) != StatePending {
				continue
			}
			if _, _, stop := r.stopReason(); stop {
				return // the run loop shuts down
			}
			r.startTask(id)
			if r.failure != "" || r.shuttingDown {
				return
			}
		}
	}
}

func (r *runner) startTask(id string) {
	t := r.g.Task(id)
	r.g.Start(id)
	tr := &taskRun{items: []any{nil}}
	r.fan[id] = tr
	switch t.GetKind() {
	case ajsv1.TaskKind_TASK_KIND_UNSPECIFIED:
		r.failNow(id, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("task kind %s is not supported", t.GetKind()), ErrTypeUnsupportedKind, nil))
		return
	case ajsv1.TaskKind_TASK_KIND_APPROVAL:
		if t.GetFanOut() != nil {
			r.failNow(id, temporal.NewNonRetryableApplicationError(
				"an approval task cannot fan out", ErrTypeUnsupportedFanOut, nil))
			return
		}
		r.startApproval(id, t)
		return
	case ajsv1.TaskKind_TASK_KIND_EVENT:
		if t.GetFanOut() != nil {
			r.failNow(id, temporal.NewNonRetryableApplicationError(
				"an event task cannot fan out", ErrTypeUnsupportedFanOut, nil))
			return
		}
		r.startEvent(id, t)
		return
	}
	if fo := t.GetFanOut(); fo != nil {
		items, err := r.g.FanOutItems(id, r.inputs)
		if err != nil {
			r.failNow(id, temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeBinding, nil))
			return
		}
		tr.fanOut, tr.items, tr.max = true, items, int(fo.GetMaxParallel())
	}
	tr.outs = make([]map[string]any, len(tr.items))
	if len(tr.items) == 0 {
		r.complete(id, tr)
		return
	}
	r.startItems(id, tr)
}

func (r *runner) startItems(id string, tr *taskRun) {
	for tr.next < len(tr.items) && (tr.max == 0 || tr.running < tr.max) {
		i := tr.next
		tr.next++
		tr.running++
		r.inflight++
		index := -1
		if tr.fanOut {
			index = i
		}
		item := tr.items[i]
		workflow.Go(r.graphCtx, func(gctx workflow.Context) { r.runItem(gctx, id, index, item) })
	}
}

// failNow fails task id before any attempt ran (its single item).
func (r *runner) failNow(id string, err error) {
	tr := r.fan[id]
	tr.next, tr.running = 1, 1
	r.inflight++
	now := workflow.Now(r.bg)
	r.indexAttempt(r.bg, id, 1, taskFailed, &now, &now, message(err), errorType(err))
	r.handle(itemResult{taskID: id, index: -1, err: err})
}

// handle accounts for one finished item.
func (r *runner) handle(res itemResult) {
	r.inflight--
	tr := r.fan[res.taskID]
	tr.running--
	switch {
	case res.cancelled:
		tr.cancelled = true
	case res.err != nil:
		if !tr.failed {
			tr.err = res.err
		}
		tr.failed = true
		tr.next = len(tr.items) // start no more items of a failed task
	default:
		i := res.index
		if i < 0 {
			i = 0
		}
		tr.outs[i] = res.outputs
	}
	t := r.g.Task(res.taskID)
	if res.err != nil && !t.GetOptional() && !r.shuttingDown && r.failure == "" {
		r.failure = fmt.Sprintf("task %s failed: %s", taskRowID(res.taskID, res.index), message(res.err))
	}
	if !r.shuttingDown && r.failure == "" {
		r.startItems(res.taskID, tr)
	}
	if tr.running == 0 && tr.next >= len(tr.items) {
		r.complete(res.taskID, tr)
	}
}

// complete records the outcome of a task whose items are all done.
func (r *runner) complete(id string, tr *taskRun) {
	var skipped []string
	switch {
	case tr.failed:
		skipped = r.g.Fail(id)
	case tr.cancelled:
		r.g.Cancel(id)
	default:
		var outputs map[string]any
		if tr.fanOut {
			outputs = MergeItemOutputs(r.g.Task(id).GetOutputs(), tr.outs)
		} else {
			outputs = tr.outs[0]
		}
		skipped = r.g.Succeed(id, outputs)
	}
	for _, s := range skipped {
		r.indexSkipped(s)
	}
	r.schedule()
}

// runItem runs one task item through its attempts and reports the outcome.
// It runs in its own coroutine, so a backoff never blocks other tasks. gctx
// is cancelled on shutdown; bg (derived from it, so it belongs to this
// coroutine) is not, so results and index writes still get through.
func (r *runner) runItem(gctx workflow.Context, id string, index int, item any) {
	bg, _ := workflow.NewDisconnectedContext(gctx)
	t := r.g.Task(id)
	rowID := taskRowID(id, index)
	fail := func(err error) {
		now := workflow.Now(bg)
		r.indexAttempt(bg, rowID, 1, taskFailed, &now, &now, message(err), errorType(err))
		r.results.Send(bg, itemResult{taskID: id, index: index, err: err})
	}
	args, err := r.g.Args(id, r.inputs, item, index >= 0)
	if err != nil {
		fail(temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeBinding, nil))
		return
	}
	mode := idempotencyMode(t)
	key := ""
	if mode == "keyed" {
		key, err = ExpandKey(t.GetIdempotency().GetKey(), KeyParams{
			RunID: r.in.RunID, TaskID: id, ItemIndex: index, Args: args,
		})
		if err != nil {
			fail(temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeIdempotencyKey, nil))
			return
		}
	}
	var itemIndex *int
	if index >= 0 {
		itemIndex = &index
	}
	input := TaskInput{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, JobVersionID: r.in.JobVersionID,
		TaskID: id, ItemIndex: itemIndex, Kind: kindName(t.GetKind()), Function: t.GetFunction(),
		Config: t.GetConfig().AsMap(), Args: args, IdempotencyMode: mode, IdempotencyKey: key,
	}
	if k := t.GetKind(); k == ajsv1.TaskKind_TASK_KIND_LLM || k == ajsv1.TaskKind_TASK_KIND_TOOL {
		input.OutputSchema = OutputSchema(t)
	}
	actCtx := workflow.WithActivityOptions(gctx, r.activityOptions(t))
	policy := policyFor(t)
	rateLimitedAttempts := 0

	for attempt := 1; ; attempt++ {
		if gctx.Err() != nil {
			r.results.Send(bg, itemResult{taskID: id, index: index, cancelled: true})
			return
		}
		started := workflow.Now(bg)
		r.indexRunning(bg, rowID, attempt, started, args)
		input.Attempt = attempt
		var raw map[string]any
		err := workflow.ExecuteActivity(actCtx, t.GetFunction(), input).Get(bg, &raw)
		finished := workflow.Now(bg)
		var res activityResult
		if err == nil {
			if res, err = decodeResult(raw); err != nil {
				err = temporal.NewNonRetryableApplicationError("task result: "+err.Error(), ErrTypeInvalidResult, nil)
			}
		}
		switch {
		case err == nil:
			r.indexSucceeded(bg, rowID, attempt, started, finished, res.Outputs, res.Usage)
			r.results.Send(bg, itemResult{taskID: id, index: index, outputs: res.Outputs})
			return
		case gctx.Err() != nil || isCanceled(err):
			r.indexEnded(bg, rowID, attempt, taskCancelled, started, finished, nil, usageFromError(err))
			r.results.Send(bg, itemResult{taskID: id, index: index, cancelled: true})
			return
		case !policy.retryable(err) || policy.exhausted(attempt):
			r.indexEnded(bg, rowID, attempt, taskFailed, started, finished, err, usageFromError(err))
			r.results.Send(bg, itemResult{taskID: id, index: index, err: err})
			return
		}
		r.indexEnded(bg, rowID, attempt, taskFailed, started, finished, err, usageFromError(err))
		wait := policy.backoff(attempt)
		if limited, after := rateLimited(err); limited {
			rateLimitedAttempts++
			wait = rateLimitBackoff(rateLimitedAttempts, after)
		}
		if workflow.Sleep(gctx, wait) != nil {
			r.results.Send(bg, itemResult{taskID: id, index: index, cancelled: true})
			return
		}
	}
}

func (r *runner) activityOptions(t *ajsv1.TaskSpec) workflow.ActivityOptions {
	startToClose := t.GetTimeouts().GetStartToClose().AsDuration()
	if startToClose <= 0 {
		startToClose = r.loaded.DefaultStartToClose
	}
	if startToClose <= 0 {
		startToClose = defaultStartToClose
	}
	return workflow.ActivityOptions{
		TaskQueue:           r.loaded.TaskQueue,
		StartToCloseTimeout: startToClose,
		HeartbeatTimeout:    t.GetTimeouts().GetHeartbeat().AsDuration(),
		WaitForCancellation: true,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
	}
}

// shutdown is the one exit path for a failed required task, the run
// timeout and cancellation: cancel every task, wait for every task
// coroutine to report (activities acknowledge the cancel, finish or time
// out), skip what never started, then write the run's final status.
func (r *runner) shutdown(status, msg string) (RunResult, error) {
	r.shuttingDown = true
	r.cancelGraph()
	r.cancelApprovals()
	r.cancelEvents()
	for r.inflight > 0 {
		var res itemResult
		r.results.Receive(r.bg, &res)
		r.handle(res)
	}
	// A fan-out interrupted before all its items were dispatched is still
	// running in the graph: its undispatched items are skipped and the task
	// ends cancelled (or failed, if one of its items failed).
	for _, id := range r.g.IDs() {
		if r.g.State(id) != StateRunning {
			continue
		}
		tr := r.fan[id]
		for i := tr.next; i < len(tr.items); i++ {
			r.indexSkipped(taskRowID(id, i))
		}
		tr.next = len(tr.items)
		if tr.failed {
			for _, s := range r.g.Fail(id) {
				r.indexSkipped(s)
			}
		} else {
			r.g.Cancel(id)
		}
	}
	for _, id := range r.g.Pending() {
		r.skip(id)
	}
	return r.finish(status, msg)
}

func (r *runner) skip(id string) {
	r.g.Skip(id)
	r.indexSkipped(id)
}

// finish writes the run's terminal status and returns the workflow outcome.
func (r *runner) finish(status, msg string) (RunResult, error) {
	r.checkLate()
	r.local(r.bg, ActivityRunFinished, RunUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, Status: status, Error: msg,
		At: workflow.Now(r.bg),
	})
	res := RunResult{Status: status}
	if r.g != nil {
		res.Tasks = make(map[string]string)
		for _, id := range r.g.IDs() {
			res.Tasks[id] = r.g.State(id).String()
		}
	}
	switch status {
	case runs.StatusSucceeded:
		return res, nil
	case runs.StatusCancelled:
		return res, temporal.NewCanceledError()
	}
	return res, temporal.NewNonRetryableApplicationError(msg, ErrTypeRunFailed, nil)
}

func (r *runner) indexAttempt(ctx workflow.Context, rowID string, attempt int, status string, started, finished *time.Time, errMsg, errType string) {
	r.local(ctx, ActivityTaskAttempt, TaskAttemptUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: rowID, Attempt: int32(attempt), //nolint:gosec // attempts are small
		Status: status, StartedAt: started, FinishedAt: finished, Error: errMsg, ErrorType: errType,
	})
}

// indexRunning records a started attempt with its resolved inputs. The
// index activity redacts them before writing.
func (r *runner) indexRunning(ctx workflow.Context, rowID string, attempt int, started time.Time, args map[string]any) {
	r.local(ctx, ActivityTaskAttempt, TaskAttemptUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: rowID, Attempt: int32(attempt), //nolint:gosec // attempts are small
		Status: taskRunning, StartedAt: &started, Inputs: args,
	})
}

// indexSucceeded records a succeeded attempt with its outputs ({} when it
// returned none). Encoding a map is deterministic (keys are sorted), so
// replays see the same input.
func (r *runner) indexSucceeded(ctx workflow.Context, rowID string, attempt int, started, finished time.Time, out map[string]any, usage *Usage) {
	if out == nil {
		out = map[string]any{}
	}
	outputs, err := json.Marshal(out)
	if err != nil {
		workflow.GetLogger(ctx).Warn("encode task outputs for the index failed", "task_id", rowID, "error", err)
		outputs = nil
	}
	r.local(ctx, ActivityTaskAttempt, TaskAttemptUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: rowID, Attempt: int32(attempt), //nolint:gosec // attempts are small
		Status: taskSucceeded, StartedAt: &started, FinishedAt: &finished, Outputs: outputs, Usage: usage,
	})
}

// indexEnded records a failed or cancelled attempt with its error type and
// the usage it incurred, so tokens billed by a failed attempt still count.
func (r *runner) indexEnded(ctx workflow.Context, rowID string, attempt int, status string, started, finished time.Time, err error, usage *Usage) {
	u := TaskAttemptUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: rowID, Attempt: int32(attempt), //nolint:gosec // attempts are small
		Status: status, StartedAt: &started, FinishedAt: &finished, Usage: usage,
	}
	if err != nil {
		u.Error, u.ErrorType = message(err), errorType(err)
	}
	r.local(ctx, ActivityTaskAttempt, u)
}

func (r *runner) indexSkipped(id string) {
	r.indexAttempt(r.bg, id, 1, taskSkipped, nil, nil, "", "")
}

// local runs an index write. The index is not the source of truth, so a
// write that still fails after its retries is logged and the run goes on.
func (r *runner) local(ctx workflow.Context, name string, arg any) {
	ctx = workflow.WithLocalActivityOptions(ctx, indexOptions)
	if err := workflow.ExecuteLocalActivity(ctx, name, arg).Get(ctx, nil); err != nil {
		workflow.GetLogger(ctx).Warn("run index write failed",
			"activity", name, "run_id", r.in.RunID, "error", err)
	}
}

func taskRowID(id string, index int) string {
	if index < 0 {
		return id
	}
	return fmt.Sprintf("%s[%d]", id, index)
}

func idempotencyMode(t *ajsv1.TaskSpec) string {
	switch t.GetIdempotency().GetMode() {
	case ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_NOT_IDEMPOTENT:
		return "not_idempotent"
	case ajsv1.IdempotencyMode_IDEMPOTENCY_MODE_KEYED:
		return "keyed"
	}
	return "idempotent"
}

func kindName(k ajsv1.TaskKind) string {
	switch k {
	case ajsv1.TaskKind_TASK_KIND_LLM:
		return "llm"
	case ajsv1.TaskKind_TASK_KIND_TOOL:
		return "tool"
	case ajsv1.TaskKind_TASK_KIND_APPROVAL:
		return "approval"
	case ajsv1.TaskKind_TASK_KIND_EVENT:
		return "event"
	}
	return "python"
}

func isCanceled(err error) bool {
	var canceled *temporal.CanceledError
	return errors.As(err, &canceled)
}

// message is the error text stored in the index: the message of the
// underlying application error, without Temporal's event bookkeeping.
func message(err error) string {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		return app.Message()
	}
	var act *temporal.ActivityError
	if errors.As(err, &act) {
		if cause := errors.Unwrap(act); cause != nil {
			return cause.Error()
		}
	}
	return err.Error()
}

func timeoutMessage(d time.Duration) string {
	return "run timed out after " + d.String()
}
