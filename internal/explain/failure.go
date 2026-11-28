package explain

import (
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// FailureInput is what Failure explains, all read in one namespace.
type FailureInput struct {
	Run *ajsv1.Run
	// TaskRuns are every attempt, in the order they ran.
	TaskRuns []*ajsv1.TaskRun
	// Upstream maps each spec task id to the tasks it depends on. Nil
	// without a spec: the path is then the failed task alone.
	Upstream map[string][]string
	// Optional lists the spec's optional tasks.
	Optional map[string]bool
	// Inputs maps a task row id to the inputs recorded for its last
	// attempt. They are redacted again here.
	Inputs map[string]map[string]any
	// Logs maps a task row id to the last log lines of its last attempt,
	// oldest first. They are redacted here.
	Logs map[string][]*ajsv1.LogLine
}

// Failure builds the explanation RunService.ExplainFailure returns. Every
// error, log line and input in it is redacted.
func Failure(in FailureInput) *ajsv1.FailureExplanation {
	run := in.Run
	status := EnumName(run.GetStatus().String(), "RUN_STATUS_")
	out := &ajsv1.FailureExplanation{
		RunId: run.GetId(), JobName: run.GetJobName(), JobVersion: run.GetJobVersion(), Status: run.GetStatus(),
		RunError: RedactText(run.GetError()), Path: []string{},
		LlmSummaryStatus: ajsv1.LlmSummaryStatus_LLM_SUMMARY_STATUS_DISABLED,
	}
	if s, err := structpb.NewStruct(RedactMap(run.GetInputs().AsMap())); err == nil {
		out.RunInputs = s
	}

	groups, last := groupTaskRuns(in.TaskRuns)
	var failedRows []string
	for _, row := range groups.order {
		if last[row].GetStatus() == ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED {
			failedRows = append(failedRows, row)
		}
	}
	optional := func(row string) bool { id, _ := SplitRowID(row); return in.Optional[id] }
	primary := -1
	if status == "failed" {
		primary = primaryIndex(run.GetError(), failedRows, optional)
	}
	for i, row := range failedRows {
		ft := failedTask(row, groups.byRow[row], in)
		if i == primary {
			out.FailedTask = ft
			continue
		}
		out.OtherFailedTasks = append(out.OtherFailedTasks, ft)
	}

	switch {
	case status == "cancelled":
		out.Classification = ajsv1.FailureClass_FAILURE_CLASS_CANCELLED
	case status != "failed":
		out.Summary = fmt.Sprintf("The run has not failed: it is %s.", status)
		if status == "succeeded" {
			out.Summary = "The run did not fail: it succeeded."
		}
		return out
	case out.FailedTask != nil:
		out.Classification = out.FailedTask.GetClassification()
	default:
		out.Classification = Classify("failed", "", run.GetError())
	}
	errText := run.GetError()
	if out.FailedTask != nil {
		errText = out.FailedTask.GetError()
	}
	out.SuggestedSteps = SuggestedStepsFor(out.Classification, errText)
	if ft := out.FailedTask; ft != nil {
		out.Path = pathTo(ft.GetTaskId(), in.Upstream, last)
	}
	out.Summary = failureSummary(out)
	return out
}

func failedTask(row string, attempts []*ajsv1.TaskRun, in FailureInput) *ajsv1.FailedTaskExplanation {
	id, item := SplitRowID(row)
	lastAttempt := attempts[len(attempts)-1]
	ft := &ajsv1.FailedTaskExplanation{
		TaskRowId: row, TaskId: id, ItemIndex: item, Attempts: int32(len(attempts)), //nolint:gosec // attempts are few
		Error: RedactText(lastAttempt.GetError()), ErrorType: lastAttempt.GetErrorType(),
		Classification: Classify("failed", lastAttempt.GetErrorType(), lastAttempt.GetError()),
	}
	ft.SuggestedSteps = SuggestedStepsFor(ft.GetClassification(), lastAttempt.GetError())
	for _, a := range attempts {
		h, _ := proto.Clone(a).(*ajsv1.TaskRun)
		h.Error = RedactText(h.GetError())
		h.Outputs = nil
		ft.History = append(ft.History, h)
	}
	for _, l := range in.Logs[row] {
		c, _ := proto.Clone(l).(*ajsv1.LogLine)
		c.Message = RedactText(c.GetMessage())
		ft.LastLogs = append(ft.LastLogs, c)
	}
	if args, ok := in.Inputs[row]; ok && args != nil {
		if s, err := structpb.NewStruct(RedactMap(args)); err == nil {
			ft.Inputs = s
		}
	}
	return ft
}

type taskRunGroups struct {
	order []string
	byRow map[string][]*ajsv1.TaskRun
}

// groupTaskRuns groups attempts by task row id in first-seen order, each
// sorted by attempt, and returns the last attempt of each row.
func groupTaskRuns(trs []*ajsv1.TaskRun) (taskRunGroups, map[string]*ajsv1.TaskRun) {
	g := taskRunGroups{byRow: map[string][]*ajsv1.TaskRun{}}
	last := map[string]*ajsv1.TaskRun{}
	for _, t := range trs {
		row := t.GetTaskId()
		if _, seen := g.byRow[row]; !seen {
			g.order = append(g.order, row)
		}
		g.byRow[row] = append(g.byRow[row], t)
		list := g.byRow[row]
		for i := len(list) - 1; i > 0 && list[i].GetAttempt() < list[i-1].GetAttempt(); i-- {
			list[i], list[i-1] = list[i-1], list[i]
		}
		last[row] = list[len(list)-1]
	}
	return g, last
}

// pathTo returns task ids from a first task to id: at each step back, the
// first upstream task (by id) that succeeded, else the first upstream task.
func pathTo(id string, upstream map[string][]string, last map[string]*ajsv1.TaskRun) []string {
	succeeded := map[string]bool{}
	for row, t := range last {
		if t.GetStatus() == ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED {
			tid, _ := SplitRowID(row)
			succeeded[tid] = true
		}
	}
	path := []string{id}
	seen := map[string]bool{id: true}
	for cur := id; ; {
		ups := upstream[cur]
		next := ""
		for _, u := range ups {
			if succeeded[u] && !seen[u] {
				next = u
				break
			}
		}
		if next == "" {
			for _, u := range ups {
				if !seen[u] {
					next = u
					break
				}
			}
		}
		if next == "" {
			break
		}
		seen[next] = true
		path = append([]string{next}, path...)
		cur = next
	}
	return path
}

func failureSummary(e *ajsv1.FailureExplanation) string {
	class := strings.ReplaceAll(ClassName(e.GetClassification()), "_", " ")
	ft := e.GetFailedTask()
	if ft == nil {
		switch {
		case e.GetStatus() == ajsv1.RunStatus_RUN_STATUS_CANCELLED:
			return "The run was cancelled."
		case e.GetRunError() != "":
			return fmt.Sprintf("The run failed (%s): %s", class, e.GetRunError())
		}
		return "The run failed, and no task error was recorded."
	}
	msg := fmt.Sprintf("Task %s failed after %d attempt(s), classified as %s", ft.GetTaskRowId(), ft.GetAttempts(), class)
	if ft.GetError() != "" {
		msg += ": " + ft.GetError()
	}
	if n := len(e.GetOtherFailedTasks()); n > 0 {
		msg += fmt.Sprintf(" (and %d more failed task(s))", n)
	}
	return msg + "."
}

// SplitRowID splits a task row id "<task>[<item>]" into the task id and the
// fan-out item; item is nil for a task that does not fan out.
func SplitRowID(row string) (string, *int32) {
	open := strings.LastIndexByte(row, '[')
	if open <= 0 || !strings.HasSuffix(row, "]") {
		return row, nil
	}
	n, err := strconv.ParseInt(row[open+1:len(row)-1], 10, 32)
	if err != nil || n < 0 {
		return row, nil
	}
	i := int32(n)
	return row[:open], &i
}
