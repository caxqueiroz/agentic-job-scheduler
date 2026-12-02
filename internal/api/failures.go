package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

const (
	// lastLogLines is how many log lines of a failed attempt the
	// explanation shows.
	lastLogLines = 20
	// maxReuseBytes bounds the outputs a retry from a task carries.
	maxReuseBytes = 1 << 20
	// defaultSummaryTimeout bounds the wait for a language model summary.
	defaultSummaryTimeout = 30 * time.Second
)

// SummaryConfig turns on language model summaries of failure explanations.
// Off by default.
type SummaryConfig struct {
	Enabled bool
	// TaskQueue is the explainer's queue. Default runs.DefaultExplainTaskQueue.
	TaskQueue string
	// Timeout bounds the wait for a summary. Default 30s.
	Timeout time.Duration
	// Summarizer runs the summary workflow. Required when Enabled.
	Summarizer runs.Summarizer
}

// ExplainFailure explains why a run failed, from the run index. Every
// error, log line and input in the answer is redacted.
func (s *RunServer) ExplainFailure(ctx context.Context, req *connect.Request[ajsv1.ExplainFailureRequest]) (*connect.Response[ajsv1.ExplainFailureResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseRunID(req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	r, err := s.getRun(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	in, err := s.failureInput(ctx, p.NamespaceID, r)
	if err != nil {
		return nil, err
	}
	e := explain.Failure(in)
	if req.Msg.GetIncludeLlmSummary() && s.summaries.Enabled && e.GetStatus() == ajsv1.RunStatus_RUN_STATUS_FAILED {
		s.addSummary(ctx, p.NamespaceID, id, e)
	}
	return connect.NewResponse(&ajsv1.ExplainFailureResponse{Explanation: e}), nil
}

// inputError is a step of gathering a failure input that failed. msg is a
// fixed string, safe to log; err may quote stored run data. broken means the
// stored data cannot be read (trying again will not help); otherwise it is a
// database error worth retrying.
type inputError struct {
	msg    string
	broken bool
	err    error
}

func (e *inputError) Error() string { return e.msg + ": " + e.err.Error() }
func (e *inputError) Unwrap() error { return e.err }

// failureInput gathers what explain.Failure needs for a run: its task
// attempts, the job graph, and the inputs and last log lines of the failed
// tasks. It never asks for a language model summary; ExplainFailure does that
// after it, and only when asked. A graph that cannot be read is logged and
// leaves the input without a path; any other error is logged and returned
// as an internal error.
func (h *handlers) failureInput(ctx context.Context, nsID uuid.UUID, r runRow) (explain.FailureInput, error) {
	in, graphErr, err := h.gatherFailureInput(ctx, nsID, r)
	if graphErr != nil {
		h.logGraphError(ctx, graphErr)
	}
	if err != nil {
		var ie *inputError
		if errors.As(err, &ie) {
			return explain.FailureInput{}, h.internalError(ctx, ie.msg, ie.err)
		}
		return explain.FailureInput{}, h.internalError(ctx, "gather failure input failed", err)
	}
	return in, nil
}

// gatherFailureInput is failureInput without logging, for callers that must
// not log raw errors (the failure classifier). graphErr, when set, is why the
// input has no graph; err, an *inputError, stops the gathering.
func (h *handlers) gatherFailureInput(ctx context.Context, nsID uuid.UUID, r runRow) (in explain.FailureInput, graphErr, err error) {
	rows, err := h.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: nsID, RunID: r.ID})
	if err != nil {
		return explain.FailureInput{}, nil, &inputError{msg: "list task runs failed", err: err}
	}
	run, err := runToProto(r, h.now())
	if err != nil {
		return explain.FailureInput{}, nil, &inputError{msg: "encode run failed", broken: true, err: err}
	}
	in = explain.FailureInput{Run: run, Inputs: map[string]map[string]any{}, Logs: map[string][]*ajsv1.LogLine{}}
	last := map[string]db.TaskRun{}
	for _, t := range rows {
		tr, err := taskRunToProto(t)
		if err != nil {
			return explain.FailureInput{}, nil, &inputError{msg: "encode task run failed", broken: true, err: err}
		}
		in.TaskRuns = append(in.TaskRuns, tr)
		if cur, ok := last[t.TaskID]; !ok || t.Attempt >= cur.Attempt {
			last[t.TaskID] = t
		}
	}
	g, graphErr := h.jobGraph(ctx, nsID, r.JobVersionID)
	if g != nil {
		in.Upstream = g.UpstreamAll()
		in.Optional = map[string]bool{}
		for _, tid := range g.IDs() {
			in.Optional[tid] = g.Task(tid).GetOptional()
		}
	}
	for row, t := range last {
		if t.Status != runs.StatusFailed && t.Status != "cancelled" {
			continue
		}
		if err := h.addFailedTaskDetail(ctx, nsID, r.ID, row, t, &in); err != nil {
			return explain.FailureInput{}, graphErr, err
		}
	}
	return in, graphErr, nil
}

// graphOf returns the task graph of a job version, or nil when its spec
// cannot be read (the explanation then has no path). The reason is logged.
func (h *handlers) graphOf(ctx context.Context, nsID, versionID uuid.UUID) *orchestrator.Graph {
	g, err := h.jobGraph(ctx, nsID, versionID)
	if err != nil {
		h.logGraphError(ctx, err)
		return nil
	}
	return g
}

// logGraphError logs why a job graph could not be read.
func (h *handlers) logGraphError(ctx context.Context, err error) {
	var ie *inputError
	if errors.As(err, &ie) {
		h.logger.WarnContext(ctx, ie.msg, "error", ie.err)
		return
	}
	h.logger.WarnContext(ctx, "explain: read job graph failed", "error", err)
}

// jobGraph returns the task graph of a job version. Errors are *inputError:
// a missing version or an unreadable spec is broken, any other read error
// is not.
func (h *handlers) jobGraph(ctx context.Context, nsID, versionID uuid.UUID) (*orchestrator.Graph, error) {
	v, err := h.q.GetJobVersionByID(ctx, db.GetJobVersionByIDParams{NamespaceID: nsID, ID: versionID})
	if err != nil {
		return nil, &inputError{msg: "explain: get job version failed", broken: errors.Is(err, pgx.ErrNoRows), err: err}
	}
	spec, err := jobspec.Decode(v.Spec)
	if err != nil {
		return nil, &inputError{msg: "explain: decode job spec failed", broken: true, err: err}
	}
	g, err := orchestrator.NewGraph(spec)
	if err != nil {
		return nil, &inputError{msg: "explain: job spec graph failed", broken: true, err: err}
	}
	return g, nil
}

// addFailedTaskDetail adds the recorded inputs and last log lines of a
// failed task row's last attempt. Errors are *inputError.
func (h *handlers) addFailedTaskDetail(ctx context.Context, nsID, runID uuid.UUID, row string, t db.TaskRun, in *explain.FailureInput) error {
	if len(t.Inputs) > 0 {
		var args map[string]any
		if err := json.Unmarshal(t.Inputs, &args); err == nil && args != nil {
			in.Inputs[row] = args
		}
	}
	taskID, item := explain.SplitRowID(row)
	params := db.ListLastTaskLogsParams{
		NamespaceID: nsID, RunID: runID, TaskID: taskID, Attempt: t.Attempt, RowLimit: lastLogLines,
	}
	if item != nil {
		params.ItemIndex = pgtype.Int4{Int32: *item, Valid: true}
	}
	logs, err := h.logs.ListLastTaskLogs(ctx, params)
	if err != nil {
		return &inputError{msg: "list task logs failed", err: err}
	}
	slices.Reverse(logs)
	for _, l := range logs {
		in.Logs[row] = append(in.Logs[row], taskLogToProto(l).GetLine())
	}
	return nil
}

// addSummary adds a language model summary to e, from the cache or from the
// explainer. Failures leave the explanation without one. Nothing about the
// explanation's content is logged.
func (h *handlers) addSummary(ctx context.Context, nsID, runID uuid.UUID, e *ajsv1.FailureExplanation) {
	e.LlmSummaryStatus = ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_UNAVAILABLE
	body, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(e)
	if err != nil {
		h.logger.WarnContext(ctx, "encode explanation for summary failed", "run_id", runID.String(), "error", err)
		return
	}
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	cached, err := h.q.GetFailureSummary(ctx, db.GetFailureSummaryParams{NamespaceID: nsID, RunID: runID, ExplanationHash: hash})
	switch {
	case err == nil:
		e.LlmSummary, e.LlmSummaryStatus = cached.Summary, ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_OK
		return
	case !errors.Is(err, pgx.ErrNoRows):
		h.logger.WarnContext(ctx, "read cached failure summary failed", "run_id", runID.String(), "error", err)
		return
	}
	cfg := h.summaries
	wait := cfg.Timeout
	if wait <= 0 {
		wait = defaultSummaryTimeout
	}
	queue := cfg.TaskQueue
	if queue == "" {
		queue = runs.DefaultExplainTaskQueue
	}
	sctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	started := time.Now()
	res, err := cfg.Summarizer.SummarizeFailure(sctx, "explain-summary:"+nsID.String()+":"+runID.String()+":"+hash,
		runs.SummarizeInput{TaskQueue: queue, Explanation: string(body)})
	if err != nil || res.Text == "" {
		h.logger.WarnContext(ctx, "failure summary unavailable", "run_id", runID.String(),
			"refused", res.Refused, "duration_ms", time.Since(started).Milliseconds(), "error", err)
		return
	}
	text := explain.RedactText(res.Text)
	if err := h.q.InsertFailureSummary(ctx, db.InsertFailureSummaryParams{
		NamespaceID: nsID, RunID: runID, ExplanationHash: hash, Summary: text,
		Provider: res.Provider, Model: res.Model,
	}); err != nil {
		h.logger.WarnContext(ctx, "store failure summary failed", "run_id", runID.String(), "error", err)
	}
	h.logger.InfoContext(ctx, "failure summary made", "run_id", runID.String(), "provider", res.Provider,
		"model", res.Model, "input_tokens", res.InputTokens, "output_tokens", res.OutputTokens,
		"duration_ms", time.Since(started).Milliseconds())
	e.LlmSummary, e.LlmSummaryStatus = text, ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_OK
}

// RetryRun starts a new run of a failed or cancelled run. With a task, the
// outputs to reuse come from the retried run's Temporal state, checked and
// frozen onto the new run before it starts; nothing is created when they
// cannot be trusted.
func (s *RunServer) RetryRun(ctx context.Context, req *connect.Request[ajsv1.RetryRunRequest]) (*connect.Response[ajsv1.RetryRunResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	trigger, err := callerTrigger(req.Msg.GetTrigger())
	if err != nil {
		return nil, err
	}
	srcID, err := parseRunID(req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	src, err := s.getRun(ctx, p.NamespaceID, srcID)
	if err != nil {
		return nil, err
	}
	if src.Status != runs.StatusFailed && src.Status != runs.StatusCancelled {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("only a failed or cancelled run can be retried; this run is "+src.Status))
	}
	if _, err := s.q.GetJobByID(ctx, db.GetJobByIDParams{NamespaceID: p.NamespaceID, ID: src.JobID}); errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("the run's job was deleted"))
	} else if err != nil {
		return nil, s.internalError(ctx, "get job failed", err)
	}
	from := req.Msg.GetFromTaskId()
	var reuseJSON []byte
	if from != "" {
		if reuseJSON, err = s.planReuse(ctx, p.NamespaceID, src, from); err != nil {
			return nil, err
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return nil, s.internalError(ctx, "generate run id failed", err)
	}
	params := db.InsertRetryRunParams{
		ID: id, NamespaceID: p.NamespaceID, RetryOfRunID: srcID, WorkflowID: runs.WorkflowID(id),
		TriggeredBy: trigger, Reuse: reuseJSON,
	}
	if from != "" {
		params.RetryFromTaskID = pgtype.Text{String: from, Valid: true}
	}
	if _, err := s.q.InsertRetryRun(ctx, params); err != nil {
		return nil, s.internalError(ctx, "insert run failed", err)
	}
	launchErr := s.runs.Launch(ctx, p.NamespaceID, id, src.JobVersionID)
	if launchErr != nil && !errors.Is(launchErr, runs.ErrRejected) {
		return nil, s.internalError(ctx, "start run failed", launchErr)
	}
	run, err := s.getRun(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "run retried", "namespace_id", p.NamespaceID.String(), "run_id", id.String(),
		"retry_of_run_id", srcID.String(), "from_task_id", from, "trigger", trigger, "status", run.Status)
	if launchErr != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("Temporal rejected the workflow start; run "+id.String()+" is marked failed"))
	}
	out, err := runToProto(run, s.now())
	if err != nil {
		return nil, s.internalError(ctx, "encode run failed", err)
	}
	return connect.NewResponse(&ajsv1.RetryRunResponse{Run: out}), nil
}

// planReuse reads the retried run's snapshot from Temporal and returns the
// validated reuse set as JSON.
func (s *RunServer) planReuse(ctx context.Context, nsID uuid.UUID, src runRow, from string) ([]byte, error) {
	g := s.graphOf(ctx, nsID, src.JobVersionID)
	if g == nil {
		return nil, s.internalError(ctx, "read job spec failed", errors.New("job version spec unreadable"))
	}
	if g.Task(from) == nil {
		return nil, invalidArgument("from_task_id %q is not a task of this job version", from)
	}
	snap, err := s.runs.ReuseSnapshot(ctx, nsID, src.ID)
	switch {
	case errors.Is(err, runs.ErrSnapshotUnavailable), errors.Is(err, runs.ErrSnapshotsUnsupported):
		s.logger.WarnContext(ctx, "reuse snapshot unavailable", "run_id", src.ID.String(), "error", err)
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("the run's history is no longer available, so its outputs cannot be reused; use Retry run"))
	case err != nil:
		s.logger.WarnContext(ctx, "reuse snapshot query failed", "run_id", src.ID.String(), "error", err)
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("the Temporal service did not answer; try again"))
	}
	reuse, err := orchestrator.PlanReuse(g, snap, src.ID.String(), from)
	if err != nil {
		var re *orchestrator.ReuseError
		if errors.As(err, &re) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(re.Reason))
		}
		return nil, s.internalError(ctx, "plan reuse failed", err)
	}
	data, err := json.Marshal(reuse)
	if err != nil {
		return nil, s.internalError(ctx, "encode reuse failed", err)
	}
	if len(data) > maxReuseBytes {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("the outputs to reuse are too large; use Retry run"))
	}
	return data, nil
}
