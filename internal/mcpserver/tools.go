package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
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
	ToolExplainFailure = "explain_failure"
)

// ToolNames lists every tool, in the order they are registered.
var ToolNames = []string{
	ToolListJobs, ToolDescribeJob, ToolStartRun, ToolGetRun, ToolListRuns,
	ToolGetTaskLogs, ToolApprove, ToolReject, ToolCancelRun, ToolExplainFailure,
}

// DeferredTools are registered with their final schemas but answer
// not_available until the API they need exists.
var DeferredTools = []string{ToolGetTaskLogs, ToolApprove, ToolReject}

// Limits shared by schemas and handlers.
const (
	maxPageSize    = 500
	maxJobNameLen  = 200
	maxTaskIDLen   = 200
	maxCommentLen  = 2000
	maxLogLines    = 1000
	maxPageToken   = 1024
	uuidPattern    = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`
	jobNamePattern = `^\S(.*\S)?$`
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
	JobName       string         `json:"job_name"`
	Version       int32          `json:"version" jsonschema:"the version described"`
	LatestVersion int32          `json:"latest_version" jsonschema:"highest deployed version of the job"`
	InputSchema   any            `json:"input_schema,omitempty" jsonschema:"JSON Schema the inputs of start_run must match, exactly as deployed: an object, or the boolean schemas true (any input) or false (no input passes); absent when the job declares no input schema"`
	Tasks         []TaskSummary  `json:"tasks" jsonschema:"the tasks of the job graph"`
	Spec          map[string]any `json:"spec" jsonschema:"the full job spec: tasks, edges, settings and schedule"`
	CodeRef       string         `json:"code_ref" jsonschema:"container image or package holding the job code"`
	SpecDigest    string         `json:"spec_digest" jsonschema:"hex SHA-256 of the canonical spec"`
	CreatedAt     string         `json:"created_at,omitempty" jsonschema:"when this version was deployed (RFC 3339)"`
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

// GetRunOutput is the output of get_run.
type GetRunOutput struct {
	Run      Run       `json:"run"`
	TaskRuns []TaskRun `json:"task_runs" jsonschema:"every task attempt so far, in order"`
}

// ListRunsInput is the input of list_runs.
type ListRunsInput struct {
	JobName       string   `json:"job_name,omitempty" jsonschema:"only runs of this job"`
	Statuses      []string `json:"statuses,omitempty" jsonschema:"only runs with one of these statuses"`
	CreatedAfter  string   `json:"created_after,omitempty" jsonschema:"only runs created at or after this RFC 3339 time, e.g. 2026-01-02T15:04:05Z"`
	CreatedBefore string   `json:"created_before,omitempty" jsonschema:"only runs created before this RFC 3339 time"`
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
	Attempt   int32  `json:"attempt,omitempty" jsonschema:"attempt number, from 1; omit for the latest attempt"`
	Limit     int32  `json:"limit,omitempty" jsonschema:"most log lines to return, 1 to 1000; default 200"`
	PageToken string `json:"page_token,omitempty" jsonschema:"next_page_token from the previous get_task_logs call"`
}

// LogLine is one task log line.
type LogLine struct {
	Time    string `json:"time" jsonschema:"RFC 3339 time"`
	Level   string `json:"level" jsonschema:"debug, info, warning or error"`
	Message string `json:"message"`
}

// GetTaskLogsOutput is the output of get_task_logs.
type GetTaskLogsOutput struct {
	RunID         string    `json:"run_id"`
	TaskID        string    `json:"task_id"`
	Attempt       int32     `json:"attempt"`
	Lines         []LogLine `json:"lines" jsonschema:"oldest first"`
	NextPageToken string    `json:"next_page_token,omitempty"`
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
	RunID     string `json:"run_id"`
	TaskID    string `json:"task_id"`
	Decision  string `json:"decision" jsonschema:"approved or rejected"`
	DecidedAt string `json:"decided_at" jsonschema:"RFC 3339 time"`
}

// ExplainFailureOutput is the output of explain_failure.
type ExplainFailureOutput struct {
	RunID   string `json:"run_id"`
	JobName string `json:"job_name"`
	Status  string `json:"status" jsonschema:"run status"`
	// Source says where the explanation comes from. "raw_error" until the
	// scheduler classifies failures (AJS-10).
	Source      string       `json:"source" jsonschema:"raw_error: the errors as recorded, without classification"`
	Summary     string       `json:"summary" jsonschema:"one plain sentence on what failed"`
	RunError    string       `json:"run_error,omitempty" jsonschema:"run-level error"`
	FailedTasks []FailedTask `json:"failed_tasks" jsonschema:"tasks whose last attempt failed, in the order they ran"`
}

// FailedTask is a task whose last attempt failed.
type FailedTask struct {
	TaskID    string        `json:"task_id"`
	Attempts  int           `json:"attempts" jsonschema:"attempts made"`
	LastError string        `json:"last_error"`
	History   []AttemptInfo `json:"history" jsonschema:"every attempt, oldest first"`
}

// AttemptInfo is one attempt in a failed task's history.
type AttemptInfo struct {
	Attempt    int32  `json:"attempt"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// ---- registration ---------------------------------------------------------

func ptr[T any](v T) *T { return &v }

var (
	readOnly    = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
	startRunAnn = &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)}
	decisionAnn = &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)}
	cancelAnn   = &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)}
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
				Description: "Get a run's status, inputs, timings and error, and every task attempt with its status and error. " +
					"A run is finished when its status is succeeded, failed or cancelled. Needs scope read.",
			}, s.getRun, uuidRule("run_id"))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolListRuns, Title: "List runs", Annotations: readOnly,
				Description: "List runs in your namespace, newest first, optionally filtered by job, status and creation time. " +
					"Results are paged: when next_page_token is present, call again with the same filters and it as page_token. Needs scope read.",
			}, s.listRuns, jobNameRule("job_name", false), statusesRule("statuses"), dateTimeRule("created_after"),
				dateTimeRule("created_before"), pageSizeRule("page_size"), maxLenRule("page_token", maxPageToken))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolGetTaskLogs, Title: "Get task logs", Annotations: readOnly,
				Description: "Get the log lines of one task attempt of a run, oldest first. Use get_run to find task IDs and attempts. " +
					"Needs scope read. Not available yet in this version of the scheduler: it answers not_available.",
			}, s.getTaskLogs, uuidRule("run_id"), taskIDRule("task_id"), minRule("attempt", 1),
				rangeRule("limit", 1, maxLogLines), maxLenRule("page_token", maxPageToken))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolApprove, Title: "Approve a waiting step", Annotations: decisionAnn,
				Description: "Approve an approval task that a run is waiting on, so the run continues. The decision is final. " +
					"Needs scope approve (in this version also read). Not available yet in this version of the scheduler: it answers not_available.",
			}, s.approve, uuidRule("run_id"), taskIDRule("task_id"), maxLenRule("comment", maxCommentLen))
		},
		func() error {
			return add(s, &mcp.Tool{
				Name: ToolReject, Title: "Reject a waiting step", Annotations: decisionAnn,
				Description: "Reject an approval task that a run is waiting on, with a reason. The decision is final and the approval task fails. " +
					"Needs scope approve (in this version also read). Not available yet in this version of the scheduler: it answers not_available.",
			}, s.reject, uuidRule("run_id"), taskIDRule("task_id"), lenRule("reason", 1, maxCommentLen))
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
				Name: ToolExplainFailure, Title: "Explain a failed run", Annotations: readOnly,
				Description: "Explain why a run failed: the run error and, for each task whose last attempt failed, its error and attempt history. " +
					"source tells where the explanation comes from; today it is raw_error, the errors as recorded. Needs scope read.",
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
	if schema, ok := spec["input_schema"]; ok && schema != nil {
		out.InputSchema = schema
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
	return GetRunOutput{Run: runFromProto(resp.Msg.GetRun()), TaskRuns: taskRunsFromProto(resp.Msg.GetTaskRuns())}, nil
}

func (s *Server) listRuns(ctx context.Context, in ListRunsInput) (ListRunsOutput, error) {
	req := &ajsv1.ListRunsRequest{JobName: in.JobName, PageSize: in.PageSize, PageToken: in.PageToken}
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

// getTaskLogs waits for the task log API (AJS-05). The run is looked up
// first, so an unknown run or a token without scope read still gets the
// answer it will get once logs exist.
func (s *Server) getTaskLogs(ctx context.Context, in GetTaskLogsInput) (GetTaskLogsOutput, error) {
	if _, err := s.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: in.RunID})); err != nil {
		return GetTaskLogsOutput{}, fromAPI("get run", err)
	}
	return GetTaskLogsOutput{}, notAvailable(ToolGetTaskLogs, "task log store (AJS-05)")
}

// approve and reject wait for the approval API (AJS-07). Until then they
// check the token and scope approve with the API, so a caller gets the
// refusal it will get once approvals exist, and only then not_available.
func (s *Server) approve(ctx context.Context, _ ApproveInput) (DecisionOutput, error) {
	if err := s.requireScope(ctx, ajsv1.Scope_SCOPE_APPROVE); err != nil {
		return DecisionOutput{}, err
	}
	return DecisionOutput{}, notAvailable(ToolApprove, "approval steps (AJS-07)")
}

func (s *Server) reject(ctx context.Context, in RejectInput) (DecisionOutput, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return DecisionOutput{}, invalidArgument("reason: must not be blank")
	}
	if err := s.requireScope(ctx, ajsv1.Scope_SCOPE_APPROVE); err != nil {
		return DecisionOutput{}, err
	}
	return DecisionOutput{}, notAvailable(ToolReject, "approval steps (AJS-07)")
}

// requireScope asks the API who the caller is (AuthService.WhoAmI) and
// checks that the token holds scope want (admin holds every scope). An
// unknown or revoked token gets unauthenticated. WhoAmI itself needs scope
// read, so a token without read is refused too: its scopes cannot be read.
func (s *Server) requireScope(ctx context.Context, want ajsv1.Scope) error {
	resp, err := s.auth.WhoAmI(ctx, connect.NewRequest(&ajsv1.WhoAmIRequest{}))
	if connect.CodeOf(err) == connect.CodePermissionDenied {
		return &ToolError{
			Code: CodePermissionDenied,
			Message: fmt.Sprintf("token lacks scope %q: until approvals are in the API, this tool also needs scope read to check the token's scopes",
				"read"),
		}
	}
	if err != nil {
		return fromAPI("check token", err)
	}
	for _, sc := range resp.Msg.GetScopes() {
		if sc == want || sc == ajsv1.Scope_SCOPE_ADMIN {
			return nil
		}
	}
	return &ToolError{
		Code:    CodePermissionDenied,
		Message: fmt.Sprintf("token lacks scope %q", enumName(want.String(), "SCOPE_")),
	}
}

func (s *Server) cancelRun(ctx context.Context, in RunIDInput) (RunOutput, error) {
	resp, err := s.runs.CancelRun(ctx, connect.NewRequest(&ajsv1.CancelRunRequest{RunId: in.RunID}))
	if err != nil {
		return RunOutput{}, fromAPI("cancel run", err)
	}
	return RunOutput{Run: runFromProto(resp.Msg.GetRun())}, nil
}

// explainFailure returns the recorded errors. When the failure explanation
// API (AJS-10) exists, it should be called here and Source set from it.
func (s *Server) explainFailure(ctx context.Context, in RunIDInput) (ExplainFailureOutput, error) {
	resp, err := s.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: in.RunID}))
	if err != nil {
		return ExplainFailureOutput{}, fromAPI("get run", err)
	}
	return explain(runFromProto(resp.Msg.GetRun()), taskRunsFromProto(resp.Msg.GetTaskRuns())), nil
}

func explain(run Run, attempts []TaskRun) ExplainFailureOutput {
	out := ExplainFailureOutput{
		RunID: run.RunID, JobName: run.JobName, Status: run.Status, Source: "raw_error",
		RunError: run.Error, FailedTasks: []FailedTask{},
	}
	var order []string
	byTask := map[string][]TaskRun{}
	for _, a := range attempts {
		if _, seen := byTask[a.TaskID]; !seen {
			order = append(order, a.TaskID)
		}
		byTask[a.TaskID] = append(byTask[a.TaskID], a)
	}
	for _, id := range order {
		hist := byTask[id]
		last := hist[0]
		for _, a := range hist {
			if a.Attempt >= last.Attempt {
				last = a
			}
		}
		if last.Status != "failed" {
			continue
		}
		ft := FailedTask{TaskID: id, Attempts: len(hist), LastError: last.Error, History: make([]AttemptInfo, 0, len(hist))}
		for _, a := range hist {
			ft.History = append(ft.History, AttemptInfo{Attempt: a.Attempt, Status: a.Status, Error: a.Error, FinishedAt: a.FinishedAt})
		}
		out.FailedTasks = append(out.FailedTasks, ft)
	}
	out.Summary = summarize(out)
	return out
}

func summarize(e ExplainFailureOutput) string {
	switch e.Status {
	case "failed":
	case "succeeded", "cancelled":
		return fmt.Sprintf("The run did not fail: it %s.", e.Status)
	default:
		return fmt.Sprintf("The run has not failed: it is %s.", e.Status)
	}
	if len(e.FailedTasks) == 0 {
		if e.RunError != "" {
			return "The run failed: " + e.RunError
		}
		return "The run failed, and no task error was recorded."
	}
	ft := e.FailedTasks[0]
	msg := fmt.Sprintf("Task %s failed after %d attempt(s)", ft.TaskID, ft.Attempts)
	if ft.LastError != "" {
		msg += ": " + ft.LastError
	}
	if n := len(e.FailedTasks) - 1; n > 0 {
		msg += fmt.Sprintf(" (and %d more failed task(s))", n)
	}
	return msg + "."
}
