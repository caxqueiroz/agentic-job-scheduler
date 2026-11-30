package mcpserver

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
)

// Tool names.
const (
	ToolListJobs       = "list_jobs"
	ToolDescribeJob    = "describe_job"
	ToolStartRun       = "start_run"
	ToolGetRun         = "get_run"
	ToolListRuns       = "list_runs"
	ToolGetTaskLogs    = "get_task_logs"
	ToolApprove        = "approve"
	ToolReject         = "reject"
	ToolCancelRun      = "cancel_run"
	ToolRetryRun       = "retry_run"
	ToolExplainFailure = "explain_failure"
	ToolSendEvent      = "send_event"
)

// ToolNames lists every tool, in the order they are registered.
var ToolNames = []string{
	ToolListJobs, ToolDescribeJob, ToolStartRun, ToolGetRun, ToolListRuns,
	ToolGetTaskLogs, ToolApprove, ToolReject, ToolCancelRun, ToolRetryRun, ToolExplainFailure,
	ToolSendEvent,
}

// Limits shared by schemas and handlers.
const (
	maxPageSize   = 500
	maxJobNameLen = 200
	// maxTaskIDLen leaves room for a fan-out suffix such as "[12]".
	maxTaskIDLen     = 220
	maxCommentLen    = 2000
	maxCommentBytes  = 4096 // the API's limit on an approval comment
	maxLogLines      = 500  // the API's largest page of log lines
	defaultLogLines  = 200
	maxPageToken     = 1024
	eventNamePattern = `^[a-z][a-z0-9_]{0,62}$`
	// maxLogPageToken is larger: a log cursor wraps the API's cursor, which
	// holds the task id.
	maxLogPageToken = 4096
	uuidPattern     = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`
	jobNamePattern  = `^\S(.*\S)?$`
)

// ---- inputs and outputs ---------------------------------------------------

// ListJobsInput is the input of list_jobs.
type ListJobsInput struct {
	PageSize  int32  `json:"page_size,omitempty" jsonschema:"jobs per page, 1 to 500; default 50"`
	PageToken string `json:"page_token,omitempty" jsonschema:"next_page_token from the previous list_jobs call; omit for the first page"`
}

// ListJobsOutput is the output of list_jobs.
type ListJobsOutput struct {
	Jobs          []Job  `json:"jobs"`
	NextPageToken string `json:"next_page_token,omitempty" jsonschema:"pass as page_token to get the next page; absent on the last page"`
}

// DescribeJobInput is the input of describe_job.
type DescribeJobInput struct {
	JobName string `json:"job_name" jsonschema:"name of the job, as returned by list_jobs"`
	Version int32  `json:"version,omitempty" jsonschema:"job version to describe; omit or 0 for the latest"`
}

// DescribeJobOutput is the output of describe_job.
type DescribeJobOutput struct {
	JobName       string           `json:"job_name"`
	Version       int32            `json:"version" jsonschema:"the version described"`
	LatestVersion int32            `json:"latest_version" jsonschema:"highest deployed version of the job"`
	InputSchema   any              `json:"input_schema,omitempty" jsonschema:"JSON Schema the inputs of start_run must match, exactly as deployed: an object, or the boolean schemas true (any input) or false (no input passes); absent when the job declares no input schema"`
	Tasks         []TaskSummary    `json:"tasks" jsonschema:"the tasks of the job graph"`
	Spec          map[string]any   `json:"spec" jsonschema:"the full job spec: tasks, edges, settings and schedule"`
	CodeRef       string           `json:"code_ref" jsonschema:"container image or package holding the job code"`
	SpecDigest    string           `json:"spec_digest" jsonschema:"hex SHA-256 of the canonical spec"`
	CreatedAt     string           `json:"created_at,omitempty" jsonschema:"when this version was deployed (RFC 3339)"`
	Schedule      *ScheduleSummary `json:"schedule,omitempty" jsonschema:"the job's current schedule; absent when it runs only when started"`
}

// ScheduleSummary is a job's current schedule, as the scheduler runs it.
type ScheduleSummary struct {
	Description     string   `json:"description" jsonschema:"the rule in words, e.g. 1st business day of the month at 10:00 (America/Sao_Paulo, calendar br)"`
	NextRunTimes    []string `json:"next_run_times" jsonschema:"the next times a run starts (RFC 3339); empty when unknown"`
	CoverageWarning string   `json:"coverage_warning,omitempty" jsonschema:"set when the calendar's holiday list runs out soon: runs after it skip weekends only"`
}

// TaskSummary names one task of a job and what it depends on.
type TaskSummary struct {
	TaskID    string   `json:"task_id"`
	DependsOn []string `json:"depends_on" jsonschema:"IDs of the tasks that must finish first"`
}

// StartRunInput is the input of start_run.
type StartRunInput struct {
	JobName string         `json:"job_name" jsonschema:"name of the job to run"`
	Version int32          `json:"version,omitempty" jsonschema:"job version to run; omit or 0 for the latest"`
	Inputs  map[string]any `json:"inputs,omitempty" jsonschema:"run inputs; must match the job's input_schema from describe_job"`
}

// RunOutput wraps one run.
type RunOutput struct {
	Run Run `json:"run"`
}

// RunIDInput names one run.
type RunIDInput struct {
	RunID string `json:"run_id" jsonschema:"run ID (UUID), as returned by start_run or list_runs"`
}

// RetryRunInput is the input of retry_run.
type RetryRunInput struct {
	RunID      string `json:"run_id" jsonschema:"ID (UUID) of the failed or cancelled run to retry"`
	FromTaskID string `json:"from_task_id,omitempty" jsonschema:"task ID of the job to start again from; the tasks that succeeded upstream of it are reused. Omit to run the whole job again"`
}

// GetRunOutput is the output of get_run.
type GetRunOutput struct {
	Run        Run         `json:"run"`
	TaskRuns   []TaskRun   `json:"task_runs" jsonschema:"every task attempt so far, in order"`
	Approvals  []Approval  `json:"approvals" jsonschema:"the run's approval steps, in the order they were requested; approve and reject act on those with status waiting"`
	EventWaits []EventWait `json:"event_waits" jsonschema:"the run's event wait steps; send_event ends those with status waiting"`
	Usage      *Usage      `json:"usage,omitempty" jsonschema:"token use and cost over every task attempt, failed ones included; absent when no attempt called a model"`
}

// ListRunsInput is the input of list_runs.
type ListRunsInput struct {
	JobName       string   `json:"job_name,omitempty" jsonschema:"only runs of this job"`
	Statuses      []string `json:"statuses,omitempty" jsonschema:"only runs with one of these statuses"`
	CreatedAfter  string   `json:"created_after,omitempty" jsonschema:"only runs created at or after this RFC 3339 time, e.g. 2026-01-02T15:04:05Z"`
	CreatedBefore string   `json:"created_before,omitempty" jsonschema:"only runs created before this RFC 3339 time"`
	Late          bool     `json:"late,omitempty" jsonschema:"only runs that went past their job's late_after"`
	PageSize      int32    `json:"page_size,omitempty" jsonschema:"runs per page, 1 to 500; default 50"`
	PageToken     string   `json:"page_token,omitempty" jsonschema:"next_page_token from the previous list_runs call with the same filters"`
}

// ListRunsOutput is the output of list_runs.
type ListRunsOutput struct {
	Runs          []Run  `json:"runs" jsonschema:"newest first"`
	NextPageToken string `json:"next_page_token,omitempty" jsonschema:"pass as page_token to get the next page; absent on the last page"`
}

// GetTaskLogsInput is the input of get_task_logs.
type GetTaskLogsInput struct {
	RunID     string `json:"run_id" jsonschema:"run ID (UUID)"`
	TaskID    string `json:"task_id" jsonschema:"task ID as shown in get_run task_runs, e.g. fetch or fetch[2]"`
	Attempt   int32  `json:"attempt,omitempty" jsonschema:"attempt number, from 1; omit for the latest attempt. With page_token, omit it or pass the attempt of the first page"`
	Limit     int32  `json:"limit,omitempty" jsonschema:"most log lines to return, 1 to 500; default 200"`
	PageToken string `json:"page_token,omitempty" jsonschema:"next_page_token from the previous get_task_logs call with the same run_id and task_id; it keeps the attempt of the first page"`
}

// LogLine is one task log line.
type LogLine struct {
	Seq     int64  `json:"seq" jsonschema:"position of the line within the attempt, from 0"`
	Time    string `json:"time" jsonschema:"RFC 3339 time"`
	Level   string `json:"level" jsonschema:"debug, info, warning or error"`
	Message string `json:"message"`
}

// GetTaskLogsOutput is the output of get_task_logs.
type GetTaskLogsOutput struct {
	RunID         string    `json:"run_id"`
	TaskID        string    `json:"task_id"`
	Attempt       int32     `json:"attempt" jsonschema:"the attempt the lines belong to"`
	Lines         []LogLine `json:"lines" jsonschema:"oldest first"`
	NextPageToken string    `json:"next_page_token,omitempty" jsonschema:"pass as page_token to get the next lines of the same attempt; absent on the last page"`
}

// ApproveInput is the input of approve.
type ApproveInput struct {
	RunID   string `json:"run_id" jsonschema:"run ID (UUID) of the run that waits for approval"`
	TaskID  string `json:"task_id" jsonschema:"ID of the approval task that is waiting"`
	Comment string `json:"comment,omitempty" jsonschema:"optional note recorded with the approval, at most 2000 characters"`
}

// RejectInput is the input of reject.
type RejectInput struct {
	RunID  string `json:"run_id" jsonschema:"run ID (UUID) of the run that waits for approval"`
	TaskID string `json:"task_id" jsonschema:"ID of the approval task that is waiting"`
	Reason string `json:"reason" jsonschema:"why the step is rejected, recorded with the decision; 1 to 2000 characters"`
}

// DecisionOutput is the output of approve and reject.
type DecisionOutput struct {
	RunID       string `json:"run_id"`
	TaskID      string `json:"task_id"`
	Decision    string `json:"decision" jsonschema:"approve or reject: the decision submitted"`
	RequestID   string `json:"request_id" jsonschema:"identifies this decision in the run's history"`
	SubmittedAt string `json:"submitted_at" jsonschema:"when the decision was submitted (RFC 3339)"`
}

// SendEventInput is the input of send_event.
type SendEventInput struct {
	JobName string `json:"job_name" jsonschema:"name of the job whose runs wait for the event"`
	Name    string `json:"name" jsonschema:"event name: a lowercase letter, then lowercase letters, digits or underscores, at most 63 characters in all"`
	Body    any    `json:"body,omitempty" jsonschema:"any JSON value of at most 64 KiB, handed to the waiting task as its body output; omit for null"`
}

// SendEventOutput is the output of send_event.
type SendEventOutput struct {
	EventID     string   `json:"event_id" jsonschema:"ID of the stored event"`
	DeliveredTo []string `json:"delivered_to" jsonschema:"IDs of the runs that were waiting for the event and got it; empty when none was waiting"`
}

// ExplainFailureOutput is the output of explain_failure, shared with the
// ajs command line.
type ExplainFailureOutput = explain.Explanation

// FailedTask is a task whose last attempt failed.
type FailedTask = explain.FailedTask

// AttemptInfo is one attempt in a failed task's history.
type AttemptInfo = explain.AttemptInfo

// ---- registration ---------------------------------------------------------

func ptr[T any](v T) *T { return &v }

var (
	readOnly     = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	startRunAnn  = &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
	decisionAnn  = &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)}
	sendEventAnn = &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
	cancelAnn    = &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)}
	retryRunAnn  = &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
)

func (s *Server) addTools() error {
	type reg func() error
	regs := []reg{
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolListJobs, Title: "List jobs", Annotations: readOnly,
				Description: "List the jobs deployed in your namespace, by name, with each job's latest version. " +
					"Results are paged: when next_page_token is present, call again with it as page_token. Needs scope read.",
			}, s.listJobs, pageSizeRule("page_size"), maxLenRule("page_token", maxPageToken))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolDescribeJob, Title: "Describe a job", Annotations: readOnly,
				Description: "Describe one job version: its tasks and their dependencies, the full spec, and input_schema, " +
					"the JSON Schema that start_run inputs must match. Call this before start_run. Needs scope read.",
			}, s.describeJob, jobNameRule("job_name", true), minRule("version", 0))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolStartRun, Title: "Start a run", Annotations: startRunAnn,
				Description: "Start a new run of a job with inputs. The inputs are checked against the job's input_schema " +
					"(see describe_job); a mismatch fails with invalid_argument and starts nothing. Every successful call " +
					"starts a new run, so do not retry a call that succeeded. Returns the run; follow it with get_run. Needs scope run.",
			}, s.startRun, jobNameRule("job_name", true), minRule("version", 0))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolGetRun, Title: "Get a run", Annotations: readOnly,
				Description: "Get a run's status, trigger, inputs, timings and error, every task attempt with its status, error, outputs " +
					"and token use and cost, the run's total cost, its approval steps, and its event waits. " +
					"A run that went past its job's late_after has late: true and late_by (e.g. \"40 min\"). " +
					"A run is finished when its status is succeeded, failed or cancelled. Needs scope read.",
			}, s.getRun, uuidRule("run_id"))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolListRuns, Title: "List runs", Annotations: readOnly,
				Description: "List runs in your namespace, newest first, optionally filtered by job, status, creation time and late (only runs that went past late_after). " +
					"Results are paged: when next_page_token is present, call again with the same filters and it as page_token. Needs scope read.",
			}, s.listRuns, jobNameRule("job_name", false), statusesRule("statuses"), dateTimeRule("created_after"),
				dateTimeRule("created_before"), pageSizeRule("page_size"), maxLenRule("page_token", maxPageToken))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolGetTaskLogs, Title: "Get task logs", Annotations: readOnly,
				Description: "Get the log lines of one task attempt of a run, oldest first. Use get_run to find task IDs " +
					"(fan-out items look like fetch[2]) and attempts; without attempt you get the latest one. Results are paged: " +
					"when next_page_token is present, call again with the same run_id and task_id and it as page_token; " +
					"the token keeps the attempt of the first page, even if a new attempt starts meanwhile. Needs scope read.",
			}, s.getTaskLogs, uuidRule("run_id"), taskIDRule("task_id"), minRule("attempt", 1),
				rangeRule("limit", 1, maxLogLines), maxLenRule("page_token", maxLogPageToken))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolApprove, Title: "Approve a waiting step", Annotations: decisionAnn,
				Description: "Approve an approval task that a run is waiting on (see approvals in get_run), so the run continues. " +
					"The decision is recorded with the name of your API token. The run applies the first decision it gets, " +
					"so confirm the outcome with get_run. A step that is not waiting fails with failed_precondition. Needs scope approve.",
			}, s.approve, uuidRule("run_id"), taskIDRule("task_id"), maxLenRule("comment", maxCommentLen))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolReject, Title: "Reject a waiting step", Annotations: decisionAnn,
				Description: "Reject an approval task that a run is waiting on (see approvals in get_run), with a reason; the approval task fails. " +
					"The decision is recorded with the name of your API token. The run applies the first decision it gets, " +
					"so confirm the outcome with get_run. A step that is not waiting fails with failed_precondition. Needs scope approve.",
			}, s.reject, uuidRule("run_id"), taskIDRule("task_id"), lenRule("reason", 1, maxCommentLen))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolSendEvent, Title: "Send an event", Annotations: sendEventAnn,
				Description: "Send a named event, with an optional JSON body, to the runs of a job that wait for it (see event_waits in get_run). " +
					"The event is stored, so a wait that accepts earlier events (accept_since) can still use it, and every run waiting for the name gets it; " +
					"delivered_to lists those runs. If it is stored but could not reach a waiting run, the call fails with unavailable: send it again, " +
					"a wait takes the first event it gets. Needs scope run.",
			}, s.sendEvent, jobNameRule("job_name", true), eventNameRule("name"))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolCancelRun, Title: "Cancel a run", Annotations: cancelAnn,
				Description: "Ask the scheduler to cancel a run. The run moves to cancelling, then cancelled once its tasks stop. " +
					"Cancelling a finished run changes nothing. Needs scope run.",
			}, s.cancelRun, uuidRule("run_id"))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolRetryRun, Title: "Retry a run", Annotations: retryRunAnn,
				Description: "Start a new run that retries a failed or cancelled run, with the same job version and inputs. " +
					"With from_task_id, the tasks that succeeded upstream of that task are reused and only it and the tasks after it run again; " +
					"without it the whole job runs again. Use explain_failure first to choose. The new run has retry_of_run_id set. " +
					"A run that has not failed or been cancelled fails with failed_precondition. Every successful call starts a new run, " +
					"so do not retry a call that succeeded; follow the new run with get_run. Needs scope run.",
			}, s.retryRun, uuidRule("run_id"), optionalTaskIDRule("from_task_id"))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolExplainFailure, Title: "Explain a failed run", Annotations: readOnly,
				Description: "Explain why a run failed: the run error and, for each task whose last attempt failed, its error, attempt history and " +
					"classification (timeout, rate_limit, tool_error, model_refusal, invalid_output, code_exception or cancelled), " +
					"with suggested next steps. Secrets in errors are redacted. Needs scope read.",
			}, s.explainFailure, uuidRule("run_id"))
		},
	}
	for _, r := range regs {
		if err := r(); err != nil {
			return err
		}
	}
	return nil
}

// ---- handlers -------------------------------------------------------------

func (s *Server) listJobs(ctx context.Context, in ListJobsInput) (ListJobsOutput, error) {
	resp, err := s.jobs.ListJobs(ctx, connect.NewRequest(&ajsv1.ListJobsRequest{PageSize: in.PageSize, PageToken: in.PageToken}))
	if err != nil {
		return ListJobsOutput{}, fromAPI("list jobs", err)
	}
	out := ListJobsOutput{Jobs: make([]Job, 0, len(resp.Msg.GetJobs())), NextPageToken: resp.Msg.GetNextPageToken()}
	for _, j := range resp.Msg.GetJobs() {
		out.Jobs = append(out.Jobs, jobFromProto(j))
	}
	return out, nil
}

func (s *Server) describeJob(ctx context.Context, in DescribeJobInput) (DescribeJobOutput, error) {
	job, err := s.jobs.GetJob(ctx, connect.NewRequest(&ajsv1.GetJobRequest{Name: in.JobName}))
	if err != nil {
		return DescribeJobOutput{}, fromAPI("get job", err)
	}
	ver, err := s.jobs.GetJobVersion(ctx, connect.NewRequest(&ajsv1.GetJobVersionRequest{JobName: in.JobName, Version: in.Version}))
	if err != nil {
		return DescribeJobOutput{}, fromAPI("get job version", err)
	}
	v := ver.Msg.GetVersion()
	spec := v.GetSpec().AsMap()
	out := DescribeJobOutput{
		JobName: v.GetJobName(), Version: v.GetVersion(), LatestVersion: job.Msg.GetJob().GetLatestVersion(),
		Tasks: tasksOf(spec), Spec: spec, CodeRef: v.GetCodeRef(), SpecDigest: v.GetSpecDigest(), CreatedAt: ts(v.GetCreatedAt()),
	}
	// Keep the schema value as deployed: {} and the boolean schemas true and
	// false are valid schemas and must not be dropped.
	if schema, err := inputschema.Raw(spec); err == nil && schema != nil {
		out.InputSchema = schema
	}
	sched, err := s.sched.GetSchedule(ctx, connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: in.JobName}))
	switch {
	case connect.CodeOf(err) == connect.CodeNotFound:
	case err != nil:
		return DescribeJobOutput{}, fromAPI("get schedule", err)
	default:
		js := sched.Msg.GetSchedule()
		sum := &ScheduleSummary{Description: js.GetDescription(), NextRunTimes: []string{}, CoverageWarning: js.GetCoverageWarning()}
		for _, t := range js.GetNextRunTimes() {
			sum.NextRunTimes = append(sum.NextRunTimes, ts(t))
		}
		out.Schedule = sum
	}
	return out, nil
}

// tasksOf lists the tasks of a spec with their dependencies, read from the
// spec's edges ("from"/"to") and each task's own "depends_on", if any.
func tasksOf(spec map[string]any) []TaskSummary {
	deps := map[string][]string{}
	if edges, ok := spec["edges"].([]any); ok {
		for _, e := range edges {
			m, _ := e.(map[string]any)
			from, _ := m["from"].(string)
			to, _ := m["to"].(string)
			if from != "" && to != "" {
				deps[to] = append(deps[to], from)
			}
		}
	}
	tasks, _ := spec["tasks"].([]any)
	out := make([]TaskSummary, 0, len(tasks))
	for _, t := range tasks {
		m, _ := t.(map[string]any)
		id, _ := m["id"].(string)
		if id == "" {
			continue
		}
		d := deps[id]
		if d == nil {
			d = []string{}
		}
		out = append(out, TaskSummary{TaskID: id, DependsOn: d})
	}
	return out
}

func (s *Server) startRun(ctx context.Context, in StartRunInput) (RunOutput, error) {
	inputs, err := structpb.NewStruct(in.Inputs)
	if err != nil {
		return RunOutput{}, invalidArgument("inputs: %v", err)
	}
	// Runs started over MCP are started by an agent.
	resp, err := s.runs.StartRun(ctx, connect.NewRequest(&ajsv1.StartRunRequest{
		JobName: in.JobName, Version: in.Version, Inputs: inputs, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_AGENT,
	}))
	if err != nil {
		return RunOutput{}, fromAPI("start run", err)
	}
	return RunOutput{Run: runFromProto(resp.Msg.GetRun())}, nil
}

func (s *Server) getRun(ctx context.Context, in RunIDInput) (GetRunOutput, error) {
	resp, err := s.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: in.RunID}))
	if err != nil {
		return GetRunOutput{}, fromAPI("get run", err)
	}
	return GetRunOutput{
		Run: runFromProto(resp.Msg.GetRun()), TaskRuns: taskRunsFromProto(resp.Msg.GetTaskRuns()),
		Approvals: approvalsFromProto(resp.Msg.GetApprovals()), EventWaits: eventWaitsFromProto(resp.Msg.GetEventWaits()), Usage: usageFromProto(resp.Msg.GetUsage()),
	}, nil
}

func (s *Server) listRuns(ctx context.Context, in ListRunsInput) (ListRunsOutput, error) {
	req := &ajsv1.ListRunsRequest{JobName: in.JobName, PageSize: in.PageSize, PageToken: in.PageToken, Late: in.Late}
	for _, name := range in.Statuses {
		st, ok := parseRunStatus(name)
		if !ok {
			return ListRunsOutput{}, invalidArgument("statuses: unknown status %q", name)
		}
		req.Statuses = append(req.Statuses, st)
	}
	var err error
	if req.CreatedAfter, err = parseTime("created_after", in.CreatedAfter); err != nil {
		return ListRunsOutput{}, err
	}
	if req.CreatedBefore, err = parseTime("created_before", in.CreatedBefore); err != nil {
		return ListRunsOutput{}, err
	}
	resp, err := s.runs.ListRuns(ctx, connect.NewRequest(req))
	if err != nil {
		return ListRunsOutput{}, fromAPI("list runs", err)
	}
	out := ListRunsOutput{Runs: make([]Run, 0, len(resp.Msg.GetRuns())), NextPageToken: resp.Msg.GetNextPageToken()}
	for _, r := range resp.Msg.GetRuns() {
		out.Runs = append(out.Runs, runFromProto(r))
	}
	return out, nil
}

func parseTime(field, v string) (*timestamppb.Timestamp, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return nil, invalidArgument("%s: want an RFC 3339 time such as 2026-01-02T15:04:05Z, got %q", field, v)
	}
	return timestamppb.New(t), nil
}

func (s *Server) cancelRun(ctx context.Context, in RunIDInput) (RunOutput, error) {
	resp, err := s.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: in.RunID}))
	if err != nil {
		return RunOutput{}, fromAPI("cancel run", err)
	}
	return RunOutput{Run: runFromProto(resp.Msg.GetRun())}, nil
}

func (s *Server) retryRun(ctx context.Context, in RetryRunInput) (RunOutput, error) {
	resp, err := s.runs.RetryRun(ctx, connect.NewRequest(&ajsv1.RetryRunRequest{
		RunId: in.RunID, FromTaskId: in.FromTaskID, Trigger: ajsv1.RunTrigger_RUN_TRIGGER_AGENT,
	}))
	if err != nil {
		return RunOutput{}, fromAPI("retry run", err)
	}
	return RunOutput{Run: runFromProto(resp.Msg.GetRun())}, nil
}

// explainFailure returns the classified, redacted errors of a run, built
// with the same classification as RunService.ExplainFailure.
func (s *Server) explainFailure(ctx context.Context, in RunIDInput) (ExplainFailureOutput, error) {
	resp, err := s.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: in.RunID}))
	if err != nil {
		return ExplainFailureOutput{}, fromAPI("get run", err)
	}
	return explain.FromProto(resp.Msg.GetRun(), resp.Msg.GetTaskRuns()), nil
}
