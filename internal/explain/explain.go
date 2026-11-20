// Package explain builds the failure explanation of a run from what the run
// index records: the run error and the attempts of each task. The MCP server
// and the ajs command line share it, so both say the same thing.
//
// Until the scheduler classifies failures (AJS-10), the explanation is the
// recorded errors without classification, and Source is "raw_error".
package explain

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// SourceRawError marks an explanation made of the errors as recorded.
const SourceRawError = "raw_error"

// Explanation says why a run failed.
type Explanation struct {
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

// Run is what the explanation needs of a run. Status is a lower-case name
// such as "failed".
type Run struct {
	RunID   string
	JobName string
	Status  string
	Error   string
}

// Attempt is one attempt of one task. Status is a lower-case name such as
// "failed"; FinishedAt is RFC 3339 or empty.
type Attempt struct {
	TaskID     string
	Attempt    int32
	Status     string
	Error      string
	FinishedAt string
}

// FromProto explains a run as GetRun returns it.
func FromProto(run *ajsv1.Run, taskRuns []*ajsv1.TaskRun) Explanation {
	r := Run{
		RunID: run.GetId(), JobName: run.GetJobName(), Error: run.GetError(),
		Status: EnumName(run.GetStatus().String(), "RUN_STATUS_"),
	}
	attempts := make([]Attempt, 0, len(taskRuns))
	for _, t := range taskRuns {
		attempts = append(attempts, Attempt{
			TaskID: t.GetTaskId(), Attempt: t.GetAttempt(), Error: t.GetError(),
			Status:     EnumName(t.GetStatus().String(), "TASK_RUN_STATUS_"),
			FinishedAt: Timestamp(t.GetFinishedAt()),
		})
	}
	return Build(r, attempts)
}

// Build explains run from its task attempts, given in the order they ran.
func Build(run Run, attempts []Attempt) Explanation {
	out := Explanation{
		RunID: run.RunID, JobName: run.JobName, Status: run.Status, Source: SourceRawError,
		RunError: run.Error, FailedTasks: []FailedTask{},
	}
	var order []string
	byTask := map[string][]Attempt{}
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

func summarize(e Explanation) string {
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

// EnumName turns RUN_STATUS_FAILED into "failed" for prefix "RUN_STATUS_".
func EnumName(full, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(full, prefix))
}

// Timestamp formats t as RFC 3339 in UTC, or "" for nil.
func Timestamp(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339Nano)
}
