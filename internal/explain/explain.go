// Package explain classifies failures, redacts secrets and builds failure
// explanations. The API's RunService.ExplainFailure builds the full
// explanation (Failure); the MCP server and the ajs command line build a
// compact one from GetRun (Build), with the same classification, so every
// surface says the same thing.
package explain

import (
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// SourceClassified marks an explanation whose errors are classified.
const SourceClassified = "classified"

// Explanation says why a run failed.
type Explanation struct {
	RunID   string `json:"run_id"`
	JobName string `json:"job_name"`
	Status  string `json:"status" jsonschema:"run status"`
	// Source says where the explanation comes from.
	Source  string `json:"source" jsonschema:"classified: the recorded errors, redacted and classified"`
	Summary string `json:"summary" jsonschema:"one plain sentence on what failed"`
	// Classification is the class of the failure that ended the run.
	Classification string       `json:"classification,omitempty" jsonschema:"timeout, rate_limit, tool_error, model_refusal, invalid_output, code_exception or cancelled"`
	SuggestedSteps []string     `json:"suggested_steps,omitempty" jsonschema:"what to try next for this classification"`
	RunError       string       `json:"run_error,omitempty" jsonschema:"run-level error"`
	FailedTasks    []FailedTask `json:"failed_tasks" jsonschema:"tasks whose last attempt failed, in the order they ran"`
}

// FailedTask is a task whose last attempt failed.
type FailedTask struct {
	TaskID         string        `json:"task_id"`
	Attempts       int           `json:"attempts" jsonschema:"attempts made"`
	LastError      string        `json:"last_error"`
	ErrorType      string        `json:"error_type,omitempty" jsonschema:"application error type of the last attempt"`
	Classification string        `json:"classification" jsonschema:"class of the last attempt's error"`
	History        []AttemptInfo `json:"history" jsonschema:"every attempt, oldest first"`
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
	ErrorType  string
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
			TaskID: t.GetTaskId(), Attempt: t.GetAttempt(), Error: t.GetError(), ErrorType: t.GetErrorType(),
			Status:     EnumName(t.GetStatus().String(), "TASK_RUN_STATUS_"),
			FinishedAt: Timestamp(t.GetFinishedAt()),
		})
	}
	return Build(r, attempts)
}

// Build explains run from its task attempts, given in the order they ran.
// Errors are redacted.
func Build(run Run, attempts []Attempt) Explanation {
	out := Explanation{
		RunID: run.RunID, JobName: run.JobName, Status: run.Status, Source: SourceClassified,
		RunError: RedactText(run.Error), FailedTasks: []FailedTask{},
	}
	for _, g := range groupAttempts(attempts) {
		last := g.last()
		if last.Status != "failed" {
			continue
		}
		ft := FailedTask{
			TaskID: g.id, Attempts: len(g.attempts), LastError: RedactText(last.Error), ErrorType: last.ErrorType,
			Classification: ClassName(Classify(last.Status, last.ErrorType, last.Error)),
			History:        make([]AttemptInfo, 0, len(g.attempts)),
		}
		for _, a := range g.attempts {
			ft.History = append(ft.History, AttemptInfo{Attempt: a.Attempt, Status: a.Status, Error: RedactText(a.Error), FinishedAt: a.FinishedAt})
		}
		out.FailedTasks = append(out.FailedTasks, ft)
	}
	if c, errText, ok := runClass(run, out.FailedTasks); ok {
		out.Classification = ClassName(c)
		out.SuggestedSteps = SuggestedStepsFor(c, errText)
	}
	out.Summary = summarize(out)
	return out
}

// runClass is the class of the failure that ended run: its primary failed
// task's, else the run's own, with the error text it was classified from.
// ok is false for a run that did not fail.
func runClass(run Run, failed []FailedTask) (c ajsv1.FailureClass, errText string, ok bool) {
	switch run.Status {
	case "cancelled":
		return ajsv1.FailureClass_FAILURE_CLASS_CANCELLED, "", true
	case "failed":
	default:
		return ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED, "", false
	}
	ids := make([]string, 0, len(failed))
	for _, f := range failed {
		ids = append(ids, f.TaskID)
	}
	if i := primaryIndex(run.Error, ids, nil); i >= 0 {
		f := failed[i]
		text := f.History[len(f.History)-1].Error
		return Classify("failed", f.ErrorType, text), text, true
	}
	return Classify("failed", "", run.Error), run.Error, true
}

type attemptGroup struct {
	id       string
	attempts []Attempt
}

func (g attemptGroup) last() Attempt {
	last := g.attempts[0]
	for _, a := range g.attempts {
		if a.Attempt >= last.Attempt {
			last = a
		}
	}
	return last
}

// groupAttempts groups attempts by task row id, in first-seen order.
func groupAttempts(attempts []Attempt) []attemptGroup {
	var out []attemptGroup
	index := map[string]int{}
	for _, a := range attempts {
		i, seen := index[a.TaskID]
		if !seen {
			i = len(out)
			index[a.TaskID] = i
			out = append(out, attemptGroup{id: a.TaskID})
		}
		out[i].attempts = append(out[i].attempts, a)
	}
	return out
}

// primaryIndex picks the failed task row that ended the run: the one the
// run error names ("task <row> failed: ..."), else the first that is not
// optional, else the first. -1 when there is none.
//
// A run that ended for a run-level reason (a run timeout, a load or retry
// error) has no primary task: its failed tasks are incidental, and the run
// error is the explanation.
func primaryIndex(runError string, rows []string, optional func(row string) bool) int {
	if len(rows) == 0 || runLevelError(runError) {
		return -1
	}
	if rest, ok := strings.CutPrefix(runError, "task "); ok {
		if row, _, ok := strings.Cut(rest, " failed"); ok {
			for i, r := range rows {
				if r == row {
					return i
				}
			}
		}
	}
	if optional != nil {
		for i, r := range rows {
			if !optional(r) {
				return i
			}
		}
	}
	return 0
}

// runLevelError reports whether a run error is the run's own (the
// orchestrator writes "task <row> failed: ..." when a task ended the run).
func runLevelError(runError string) bool {
	return runError != "" && !strings.HasPrefix(runError, "task ")
}

func summarize(e Explanation) string {
	switch e.Status {
	case "failed":
	case "succeeded", "cancelled":
		return fmt.Sprintf("The run did not fail: it %s.", e.Status)
	default:
		return fmt.Sprintf("The run has not failed: it is %s.", e.Status)
	}
	ids := make([]string, 0, len(e.FailedTasks))
	for _, f := range e.FailedTasks {
		ids = append(ids, f.TaskID)
	}
	i := primaryIndex(e.RunError, ids, nil)
	if i < 0 {
		if e.RunError != "" {
			return "The run failed: " + e.RunError
		}
		return "The run failed, and no task error was recorded."
	}
	ft := e.FailedTasks[i]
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
