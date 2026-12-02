package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// The views are the --json output: stable snake_case fields, times in RFC
// 3339 UTC. The human output renders the same views.

type runView struct {
	RunID             string         `json:"run_id"`
	JobName           string         `json:"job_name"`
	JobVersion        int32          `json:"job_version"`
	Status            string         `json:"status"`
	Trigger           string         `json:"trigger,omitempty"`
	Inputs            map[string]any `json:"inputs,omitempty"`
	WorkflowID        string         `json:"workflow_id,omitempty"`
	CreatedAt         string         `json:"created_at,omitempty"`
	StartedAt         string         `json:"started_at,omitempty"`
	FinishedAt        string         `json:"finished_at,omitempty"`
	CancelRequestedAt string         `json:"cancel_requested_at,omitempty"`
	Error             string         `json:"error,omitempty"`
	RetryOfRunID      string         `json:"retry_of_run_id,omitempty"`
	RetryFromTaskID   string         `json:"retry_from_task_id,omitempty"`
	// LateBy is set for a late run: how late, as runs.LateBy writes it.
	LateBy string `json:"late_by,omitempty"`
}

type taskRunView struct {
	TaskID     string         `json:"task_id"`
	Attempt    int32          `json:"attempt"`
	Status     string         `json:"status"`
	StartedAt  string         `json:"started_at,omitempty"`
	FinishedAt string         `json:"finished_at,omitempty"`
	Error      string         `json:"error,omitempty"`
	Outputs    map[string]any `json:"outputs,omitempty"`
	Model      string         `json:"model,omitempty"`
	Usage      *usageView     `json:"usage,omitempty"`
	// Set when the attempt did not run: its outputs were reused from this run.
	ReusedFromRunID string `json:"reused_from_run_id,omitempty"`
}

// usageView is token use and cost; costs are exact, in pico-USD and as a
// USD decimal string.
type usageView struct {
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CostPusd     int64  `json:"cost_pusd"`
	CostUSD      string `json:"cost_usd,omitempty"`
	CostComplete bool   `json:"cost_complete"`
}

type statusView struct {
	Run      runView       `json:"run"`
	TaskRuns []taskRunView `json:"task_runs"`
	// Totals over every task attempt. Unset when no attempt used a model.
	Usage      *usageView      `json:"usage,omitempty"`
	EventWaits []eventWaitView `json:"event_waits,omitempty"`
	// loc is the zone of the waiting text; local time when nil.
	loc *time.Location
}

// eventWaitView is the wait step of an event task.
type eventWaitView struct {
	TaskID     string `json:"task_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Since      string `json:"since,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	Deadline   string `json:"deadline,omitempty"`
	ReceivedAt string `json:"received_at,omitempty"`
	EventID    string `json:"event_id,omitempty"`
}

// setEventWaits adds the run's event waits; loc is the zone for the waiting
// text (local time when nil).
func (v *statusView) setEventWaits(in []*ajsv1.EventWait, loc *time.Location) {
	v.loc = loc
	for _, w := range in {
		v.EventWaits = append(v.EventWaits, eventWaitView{
			TaskID: w.GetTaskId(), Name: w.GetName(), Status: explain.EnumName(w.GetStatus().String(), "EVENT_WAIT_STATUS_"),
			Since: explain.Timestamp(w.GetSince()), StartedAt: explain.Timestamp(w.GetStartedAt()),
			Deadline: explain.Timestamp(w.GetDeadline()), ReceivedAt: explain.Timestamp(w.GetReceivedAt()),
			EventID: w.GetEventId(),
		})
	}
}

// writeEventWaits prints one line for each event task still waiting:
// "close  waiting for event month_end_close since 10:00, times out at 20:00".
func writeEventWaits(w io.Writer, v statusView) {
	loc := v.loc
	if loc == nil {
		loc = time.Local
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	n := 0
	for _, e := range v.EventWaits {
		if e.Status != "waiting" {
			continue
		}
		started, err1 := time.Parse(time.RFC3339Nano, e.StartedAt)
		deadline, err2 := time.Parse(time.RFC3339Nano, e.Deadline)
		if err1 != nil || err2 != nil {
			continue
		}
		if n == 0 {
			_, _ = fmt.Fprintln(tw)
		}
		n++
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", e.TaskID, runs.WaitingText(e.Name, started, deadline, loc))
	}
	_ = tw.Flush()
}

type runsView struct {
	Runs          []runView `json:"runs"`
	NextPageToken string    `json:"next_page_token,omitempty"`
}

type logView struct {
	TaskID    string `json:"task_id"`
	ItemIndex *int32 `json:"item_index,omitempty"`
	Attempt   int32  `json:"attempt"`
	TaskRowID string `json:"task_row_id"`
	Seq       int64  `json:"seq"`
	Time      string `json:"time,omitempty"`
	Level     string `json:"level"`
	Message   string `json:"message"`
}

type deployView struct {
	JobName    string `json:"job_name"`
	Version    int32  `json:"version"`
	CodeRef    string `json:"code_ref"`
	SpecDigest string `json:"spec_digest"`
	CreatedAt  string `json:"created_at,omitempty"`
	// Schedule is set when the version deployed has one.
	Schedule *deployScheduleView `json:"schedule,omitempty"`
}

type deployScheduleView struct {
	Description             string   `json:"description"`
	NextRunTimes            []string `json:"next_run_times"`
	NextRunTimesUnavailable bool     `json:"next_run_times_unavailable,omitempty"`
	CoverageWarning         string   `json:"coverage_warning,omitempty"`
	Paused                  bool     `json:"paused"`
	PauseNote               string   `json:"pause_note,omitempty"`
	timezone                string
}

func runFromProto(r *ajsv1.Run) runView {
	out := runView{
		RunID: r.GetId(), JobName: r.GetJobName(), JobVersion: r.GetJobVersion(),
		Status:     explain.EnumName(r.GetStatus().String(), "RUN_STATUS_"),
		WorkflowID: r.GetWorkflowId(),
		CreatedAt:  explain.Timestamp(r.GetCreatedAt()), StartedAt: explain.Timestamp(r.GetStartedAt()),
		FinishedAt: explain.Timestamp(r.GetFinishedAt()), CancelRequestedAt: explain.Timestamp(r.GetCancelRequestedAt()),
		Error: r.GetError(), RetryOfRunID: r.GetRetryOfRunId(), RetryFromTaskID: r.GetRetryFromTaskId(),
	}
	if t := r.GetTrigger(); t != ajsv1.RunTrigger_RUN_TRIGGER_UNSPECIFIED {
		out.Trigger = explain.EnumName(t.String(), "RUN_TRIGGER_")
	}
	if in := r.GetInputs(); in != nil && len(in.GetFields()) > 0 {
		out.Inputs = in.AsMap()
	}
	if r.GetLateAt() != nil {
		out.LateBy = runs.LateBy(r.GetLateBy().AsDuration())
	}
	return out
}

// usageFromProto returns nil for no usage: no tokens and no cost.
func usageFromProto(u *ajsv1.Usage) *usageView {
	if u.GetInputTokens() == 0 && u.GetOutputTokens() == 0 && u.GetCostPusd() == 0 {
		return nil
	}
	return &usageView{
		InputTokens: u.GetInputTokens(), OutputTokens: u.GetOutputTokens(),
		CostPusd: u.GetCostPusd(), CostUSD: u.GetCostUsd(), CostComplete: u.GetCostComplete(),
	}
}

func statusFromProto(r *ajsv1.Run, trs []*ajsv1.TaskRun, total *ajsv1.Usage) statusView {
	out := statusView{Run: runFromProto(r), TaskRuns: make([]taskRunView, 0, len(trs)), Usage: usageFromProto(total)}
	for _, t := range trs {
		v := taskRunView{
			TaskID: t.GetTaskId(), Attempt: t.GetAttempt(),
			Status:    explain.EnumName(t.GetStatus().String(), "TASK_RUN_STATUS_"),
			StartedAt: explain.Timestamp(t.GetStartedAt()), FinishedAt: explain.Timestamp(t.GetFinishedAt()),
			Error: t.GetError(), Model: t.GetModel(), Usage: usageFromProto(t.GetUsage()),
			ReusedFromRunID: t.GetReusedFromRunId(),
		}
		if o := t.GetOutputs(); o != nil && len(o.GetFields()) > 0 {
			v.Outputs = o.AsMap()
		}
		out.TaskRuns = append(out.TaskRuns, v)
	}
	return out
}

func logFromProto(l *ajsv1.TaskLog) logView {
	out := logView{
		TaskID: l.GetTaskId(), Attempt: l.GetAttempt(), TaskRowID: l.GetTaskRowId(),
		Seq: l.GetLine().GetSeq(), Time: explain.Timestamp(l.GetLine().GetTime()),
		Level: explain.EnumName(l.GetLine().GetLevel().String(), "LOG_LEVEL_"), Message: l.GetLine().GetMessage(),
	}
	if out.Level == "unspecified" {
		out.Level = "info"
	}
	if l.ItemIndex != nil {
		i := l.GetItemIndex()
		out.ItemIndex = &i
	}
	return out
}

func deployFromProto(v *ajsv1.JobVersion, s *ajsv1.JobSchedule) deployView {
	out := deployView{
		JobName: v.GetJobName(), Version: v.GetVersion(), CodeRef: v.GetCodeRef(),
		SpecDigest: v.GetSpecDigest(), CreatedAt: explain.Timestamp(v.GetCreatedAt()),
	}
	if s != nil {
		sv := &deployScheduleView{
			Description: s.GetDescription(), NextRunTimes: []string{},
			NextRunTimesUnavailable: s.GetNextRunTimesUnavailable(), CoverageWarning: s.GetCoverageWarning(),
			Paused: s.GetPaused(), PauseNote: s.GetPauseNote(),
			timezone: s.GetTimezone(),
		}
		for _, t := range s.GetNextRunTimes() {
			sv.NextRunTimes = append(sv.NextRunTimes, explain.Timestamp(t))
		}
		out.Schedule = sv
	}
	return out
}

// ---- human output -----------------------------------------------------------

// humanTime shortens an RFC 3339 time to seconds; "-" when empty.
func humanTime(s string) string {
	if s == "" {
		return "-"
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// oneLine keeps a table cell on one line.
func oneLine(s string) string {
	return orDash(strings.Join(strings.Fields(s), " "))
}

func writeRuns(w io.Writer, v runsView) {
	if len(v.Runs) == 0 {
		_, _ = fmt.Fprintln(w, "No runs.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "RUN ID\tJOB\tVERSION\tSTATUS\tCREATED\tFINISHED")
	for _, r := range v.Runs {
		status := r.Status
		if r.LateBy != "" {
			status += " (late by " + r.LateBy + ")"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\n",
			r.RunID, r.JobName, r.JobVersion, status, humanTime(r.CreatedAt), humanTime(r.FinishedAt))
	}
	_ = tw.Flush()
	if v.NextPageToken != "" {
		_, _ = fmt.Fprintf(w, "\nMore runs: --page-token %s\n", v.NextPageToken)
	}
}

// retryOf names the run a retry repeats, and the task it started from.
func retryOf(r runView) string {
	if r.RetryFromTaskID == "" {
		return "run " + r.RetryOfRunID
	}
	return fmt.Sprintf("run %s, from task %s", r.RetryOfRunID, r.RetryFromTaskID)
}

func writeStatus(w io.Writer, v statusView) {
	r := v.Run
	tw := tabwriter.NewWriter(w, 0, 0, 1, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Run:\t%s\n", r.RunID)
	_, _ = fmt.Fprintf(tw, "Job:\t%s (version %d)\n", r.JobName, r.JobVersion)
	_, _ = fmt.Fprintf(tw, "Status:\t%s\n", r.Status)
	if r.LateBy != "" {
		_, _ = fmt.Fprintf(tw, "Late by:\t%s\n", r.LateBy)
	}
	if r.Trigger != "" {
		_, _ = fmt.Fprintf(tw, "Trigger:\t%s\n", r.Trigger)
	}
	if r.RetryOfRunID != "" {
		_, _ = fmt.Fprintf(tw, "Retry of:\t%s\n", retryOf(r))
	}
	_, _ = fmt.Fprintf(tw, "Created:\t%s\n", humanTime(r.CreatedAt))
	_, _ = fmt.Fprintf(tw, "Started:\t%s\n", humanTime(r.StartedAt))
	_, _ = fmt.Fprintf(tw, "Finished:\t%s\n", humanTime(r.FinishedAt))
	if r.CancelRequestedAt != "" {
		_, _ = fmt.Fprintf(tw, "Cancel requested:\t%s\n", humanTime(r.CancelRequestedAt))
	}
	if r.Error != "" {
		_, _ = fmt.Fprintf(tw, "Error:\t%s\n", oneLine(r.Error))
	}
	if v.Usage != nil {
		_, _ = fmt.Fprintf(tw, "Usage:\t%s\n", usageLine(v.Usage))
	}
	_ = tw.Flush()
	_, _ = fmt.Fprintln(w)
	if len(v.TaskRuns) == 0 {
		_, _ = fmt.Fprintln(w, "No task attempts yet.")
		writeEventWaits(w, v)
		return
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TASK\tATTEMPT\tSTATUS\tSTARTED\tFINISHED\tERROR")
	for _, t := range v.TaskRuns {
		status := t.Status
		if t.ReusedFromRunID != "" {
			status += " (reused)"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\t%s\n",
			t.TaskID, t.Attempt, status, humanTime(t.StartedAt), humanTime(t.FinishedAt), oneLine(t.Error))
	}
	_ = tw.Flush()
	writeEventWaits(w, v)
}

// usageLine renders token use and cost, e.g. "120 input + 40 output tokens, $0.00096".
func usageLine(u *usageView) string {
	s := fmt.Sprintf("%d input + %d output tokens, $%s", u.InputTokens, u.OutputTokens, orDash(u.CostUSD))
	if !u.CostComplete {
		s += " (incomplete: a model had no price)"
	}
	return s
}

func writeLog(w io.Writer, l logView) {
	_, _ = fmt.Fprintf(w, "%s %-5s %s#%d %s\n", humanTime(l.Time), strings.ToUpper(l.Level), l.TaskRowID, l.Attempt, l.Message)
}

func writeExplanation(w io.Writer, e explain.Explanation) {
	_, _ = fmt.Fprintf(w, "Run %s (%s): %s\n", e.RunID, e.JobName, e.Status)
	_, _ = fmt.Fprintln(w, e.Summary)
	if e.Classification != "" {
		_, _ = fmt.Fprintf(w, "Classification: %s\n", e.Classification)
	}
	if e.RunError != "" {
		_, _ = fmt.Fprintf(w, "\nRun error: %s\n", oneLine(e.RunError))
	}
	if len(e.FailedTasks) > 0 {
		_, _ = fmt.Fprintln(w, "\nFailed tasks:")
		for _, ft := range e.FailedTasks {
			_, _ = fmt.Fprintf(w, "  %s (%s), %d attempt(s), last error: %s\n", ft.TaskID, ft.Classification, ft.Attempts, oneLine(ft.LastError))
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			for _, a := range ft.History {
				_, _ = fmt.Fprintf(tw, "    attempt %d\t%s\t%s\t%s\n", a.Attempt, a.Status, humanTime(a.FinishedAt), oneLine(a.Error))
			}
			_ = tw.Flush()
		}
	}
	if len(e.SuggestedSteps) > 0 {
		_, _ = fmt.Fprintln(w, "\nNext steps:")
		for _, s := range e.SuggestedSteps {
			_, _ = fmt.Fprintf(w, "  - %s\n", s)
		}
	}
}

// deployNextShown is how many upcoming run times deploy prints.
const deployNextShown = 3

func writeDeploy(w io.Writer, d deployView) {
	_, _ = fmt.Fprintf(w, "Deployed %s version %d.\n", d.JobName, d.Version)
	_, _ = fmt.Fprintf(w, "Code:     %s\n", d.CodeRef)
	_, _ = fmt.Fprintf(w, "Digest:   %s\n", d.SpecDigest)
	s := d.Schedule
	if s == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Schedule: %s\n", s.Description)
	if s.Paused {
		_, _ = fmt.Fprintf(w, "State:    paused; it starts no run until it is resumed\n")
	}
	_, _ = fmt.Fprintf(w, "Next:     %s\n", nextRuns(s))
	if s.CoverageWarning != "" {
		_, _ = fmt.Fprintf(w, "Warning:  %s\n", s.CoverageWarning)
	}
}

// nextRuns lists the first upcoming run times in the schedule's zone.
func nextRuns(s *deployScheduleView) string {
	switch {
	case s.Paused:
		return "none while paused"
	case s.NextRunTimesUnavailable:
		return "unavailable (the scheduler could not be asked)"
	case len(s.NextRunTimes) == 0:
		return "none in the next 13 months"
	}
	loc, err := time.LoadLocation(s.timezone)
	if err != nil {
		loc = time.UTC
	}
	var out []string
	for _, v := range s.NextRunTimes[:min(len(s.NextRunTimes), deployNextShown)] {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			out = append(out, v)
			continue
		}
		out = append(out, t.In(loc).Format(time.RFC3339))
	}
	return strings.Join(out, ", ")
}
