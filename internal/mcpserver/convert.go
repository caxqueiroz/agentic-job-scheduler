package mcpserver

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Job is a deployed job.
type Job struct {
	Name          string `json:"name" jsonschema:"job name; pass it to describe_job and start_run"`
	LatestVersion int32  `json:"latest_version" jsonschema:"highest deployed version"`
	CreatedAt     string `json:"created_at,omitempty" jsonschema:"RFC 3339 time"`
	UpdatedAt     string `json:"updated_at,omitempty" jsonschema:"RFC 3339 time"`
}

// Run is one execution of a job version.
type Run struct {
	RunID             string         `json:"run_id" jsonschema:"run ID (UUID)"`
	JobName           string         `json:"job_name"`
	JobVersion        int32          `json:"job_version"`
	Status            string         `json:"status" jsonschema:"pending, running, cancelling, succeeded, failed or cancelled"`
	Trigger           string         `json:"trigger,omitempty" jsonschema:"what started the run: manual, schedule, webhook, agent or api"`
	Inputs            map[string]any `json:"inputs,omitempty" jsonschema:"inputs the run was started with"`
	CreatedAt         string         `json:"created_at,omitempty" jsonschema:"RFC 3339 time"`
	StartedAt         string         `json:"started_at,omitempty" jsonschema:"RFC 3339 time"`
	FinishedAt        string         `json:"finished_at,omitempty" jsonschema:"RFC 3339 time"`
	CancelRequestedAt string         `json:"cancel_requested_at,omitempty" jsonschema:"RFC 3339 time"`
	Error             string         `json:"error,omitempty" jsonschema:"run-level error, if the run failed"`
	RetryOfRunID      string         `json:"retry_of_run_id,omitempty" jsonschema:"set on a run started by retry_run: the run it retries"`
	RetryFromTaskID   string         `json:"retry_from_task_id,omitempty" jsonschema:"set when the retry started from a task: that task's ID"`
	Late              bool           `json:"late,omitempty" jsonschema:"true when the run went past its job's late_after"`
	LateBy            string         `json:"late_by,omitempty" jsonschema:"how late, e.g. \"40 min\"; absent when not late"`
}

// TaskRun is one attempt of one task.
type TaskRun struct {
	TaskID     string         `json:"task_id" jsonschema:"task ID; fan-out instances look like task[index]"`
	Attempt    int32          `json:"attempt" jsonschema:"attempt number, from 1"`
	Status     string         `json:"status" jsonschema:"pending, running, waiting (an approval task), succeeded, failed, cancelled or skipped"`
	StartedAt  string         `json:"started_at,omitempty" jsonschema:"RFC 3339 time"`
	FinishedAt string         `json:"finished_at,omitempty" jsonschema:"RFC 3339 time"`
	Error      string         `json:"error,omitempty" jsonschema:"error of this attempt, if it failed"`
	Outputs    map[string]any `json:"outputs,omitempty" jsonschema:"outputs of a succeeded attempt"`
	Model      string         `json:"model,omitempty" jsonschema:"language model the attempt called (llm tasks)"`
	Usage      *Usage         `json:"usage,omitempty" jsonschema:"token use and cost of the attempt; absent when it called no model"`
	ReusedFrom string         `json:"reused_from_run_id,omitempty" jsonschema:"set when the attempt did not run: its outputs were reused from this run (a retry from a later task)"`
}

// Usage is token use and cost. Costs are exact.
type Usage struct {
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CostPusd     int64  `json:"cost_pusd" jsonschema:"cost in pico-USD (1e-12 USD)"`
	CostUSD      string `json:"cost_usd,omitempty" jsonschema:"the cost as an exact USD decimal string, e.g. 0.0675"`
	CostComplete bool   `json:"cost_complete" jsonschema:"false when a model had no configured price: the cost then covers only priced calls"`
}

// Approval is the approval step of an approval task.
type Approval struct {
	TaskID           string `json:"task_id" jsonschema:"the approval task; pass it to approve or reject"`
	Status           string `json:"status" jsonschema:"waiting, approved, rejected, timed_out or cancelled"`
	Message          string `json:"message,omitempty" jsonschema:"what the job asks the approver"`
	RequestedAt      string `json:"requested_at,omitempty" jsonschema:"RFC 3339 time"`
	ExpiresAt        string `json:"expires_at,omitempty" jsonschema:"when the approval times out (RFC 3339); absent without a timeout"`
	OnTimeout        string `json:"on_timeout,omitempty" jsonschema:"approve or reject: the outcome on timeout"`
	DecidedBy        string `json:"decided_by,omitempty" jsonschema:"name of the API token that decided; absent for a timeout or cancellation"`
	DecidedByTokenID string `json:"decided_by_token_id,omitempty" jsonschema:"ID of the API token that decided"`
	DecidedAt        string `json:"decided_at,omitempty" jsonschema:"RFC 3339 time"`
	Comment          string `json:"comment,omitempty" jsonschema:"comment or reason recorded with the decision"`
}

// EventWait is the wait step of an event task.
type EventWait struct {
	TaskID     string `json:"task_id" jsonschema:"the event task"`
	Name       string `json:"name" jsonschema:"name of the event it waits for"`
	Status     string `json:"status" jsonschema:"waiting, received, timed_out or cancelled"`
	Since      string `json:"since,omitempty" jsonschema:"events received at or after this time count (RFC 3339)"`
	StartedAt  string `json:"started_at,omitempty" jsonschema:"when the task started waiting (RFC 3339)"`
	Deadline   string `json:"deadline,omitempty" jsonschema:"when the wait times out (RFC 3339)"`
	ReceivedAt string `json:"received_at,omitempty" jsonschema:"when the event it took was received (RFC 3339); absent unless received"`
	EventID    string `json:"event_id,omitempty" jsonschema:"ID of the event it took; absent unless received"`
	Waiting    string `json:"waiting,omitempty" jsonschema:"for a waiting step, what it waits for in words, with times in UTC"`
}

// runStatuses maps tool status names to the API enum, in display order.
var runStatuses = []struct {
	name string
	v    ajsv1.RunStatus
}{
	{"pending", ajsv1.RunStatus_RUN_STATUS_PENDING},
	{"running", ajsv1.RunStatus_RUN_STATUS_RUNNING},
	{"cancelling", ajsv1.RunStatus_RUN_STATUS_CANCELLING},
	{"succeeded", ajsv1.RunStatus_RUN_STATUS_SUCCEEDED},
	{"failed", ajsv1.RunStatus_RUN_STATUS_FAILED},
	{"cancelled", ajsv1.RunStatus_RUN_STATUS_CANCELLED},
}

func runStatusNames() []any {
	out := make([]any, 0, len(runStatuses))
	for _, s := range runStatuses {
		out = append(out, s.name)
	}
	return out
}

func parseRunStatus(name string) (ajsv1.RunStatus, bool) {
	for _, s := range runStatuses {
		if s.name == name {
			return s.v, true
		}
	}
	return 0, false
}

// enumName turns RUN_STATUS_FAILED into "failed".
func enumName(full, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(full, prefix))
}

func ts(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339Nano)
}

func jobFromProto(j *ajsv1.Job) Job {
	return Job{
		Name: j.GetName(), LatestVersion: j.GetLatestVersion(),
		CreatedAt: ts(j.GetCreatedAt()), UpdatedAt: ts(j.GetUpdatedAt()),
	}
}

func runFromProto(r *ajsv1.Run) Run {
	out := Run{
		RunID: r.GetId(), JobName: r.GetJobName(), JobVersion: r.GetJobVersion(),
		Status:    enumName(r.GetStatus().String(), "RUN_STATUS_"),
		CreatedAt: ts(r.GetCreatedAt()), StartedAt: ts(r.GetStartedAt()), FinishedAt: ts(r.GetFinishedAt()),
		CancelRequestedAt: ts(r.GetCancelRequestedAt()), Error: r.GetError(),
		RetryOfRunID: r.GetRetryOfRunId(), RetryFromTaskID: r.GetRetryFromTaskId(),
	}
	if t := r.GetTrigger(); t != ajsv1.RunTrigger_RUN_TRIGGER_UNSPECIFIED {
		out.Trigger = enumName(t.String(), "RUN_TRIGGER_")
	}
	if in := r.GetInputs(); in != nil && len(in.GetFields()) > 0 {
		out.Inputs = in.AsMap()
	}
	if r.GetLateAt() != nil {
		out.Late = true
		out.LateBy = runs.LateBy(r.GetLateBy().AsDuration())
	}
	return out
}

// usageFromProto returns nil for no usage: no tokens and no cost.
func usageFromProto(u *ajsv1.Usage) *Usage {
	if u.GetInputTokens() == 0 && u.GetOutputTokens() == 0 && u.GetCostPusd() == 0 {
		return nil
	}
	return &Usage{
		InputTokens: u.GetInputTokens(), OutputTokens: u.GetOutputTokens(),
		CostPusd: u.GetCostPusd(), CostUSD: u.GetCostUsd(), CostComplete: u.GetCostComplete(),
	}
}

func taskRunFromProto(t *ajsv1.TaskRun) TaskRun {
	out := TaskRun{
		TaskID: t.GetTaskId(), Attempt: t.GetAttempt(),
		Status:    enumName(t.GetStatus().String(), "TASK_RUN_STATUS_"),
		StartedAt: ts(t.GetStartedAt()), FinishedAt: ts(t.GetFinishedAt()), Error: t.GetError(),
		Model: t.GetModel(), Usage: usageFromProto(t.GetUsage()), ReusedFrom: t.GetReusedFromRunId(),
	}
	if o := t.GetOutputs(); o != nil && len(o.GetFields()) > 0 {
		out.Outputs = o.AsMap()
	}
	return out
}

func approvalsFromProto(in []*ajsv1.Approval) []Approval {
	out := make([]Approval, 0, len(in))
	for _, a := range in {
		out = append(out, Approval{
			TaskID: a.GetTaskId(), Status: enumName(a.GetStatus().String(), "APPROVAL_STATUS_"),
			Message: a.GetMessage(), RequestedAt: ts(a.GetRequestedAt()), ExpiresAt: ts(a.GetExpiresAt()),
			OnTimeout: a.GetOnTimeout(), DecidedBy: a.GetDecidedBy(), DecidedByTokenID: a.GetDecidedByTokenId(),
			DecidedAt: ts(a.GetDecidedAt()), Comment: a.GetComment(),
		})
	}
	return out
}

func taskRunsFromProto(in []*ajsv1.TaskRun) []TaskRun {
	out := make([]TaskRun, 0, len(in))
	for _, t := range in {
		out = append(out, taskRunFromProto(t))
	}
	return out
}

func eventWaitsFromProto(in []*ajsv1.EventWait) []EventWait {
	out := make([]EventWait, 0, len(in))
	for _, w := range in {
		v := EventWait{
			TaskID: w.GetTaskId(), Name: w.GetName(), Status: enumName(w.GetStatus().String(), "EVENT_WAIT_STATUS_"),
			Since: ts(w.GetSince()), StartedAt: ts(w.GetStartedAt()), Deadline: ts(w.GetDeadline()),
			ReceivedAt: ts(w.GetReceivedAt()), EventID: w.GetEventId(),
		}
		if w.GetStatus() == ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_WAITING {
			v.Waiting = runs.WaitingText(v.Name, w.GetStartedAt().AsTime(), w.GetDeadline().AsTime(), time.UTC)
		}
		out = append(out, v)
	}
	return out
}
