package orchestrator

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// lateStart is the workflow start time of the late tests.
var lateStart = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

// lateJob is a job of the given tasks, late after lateAfter (none when zero).
func lateJob(lateAfter time.Duration, tasks ...*ajsv1.TaskSpec) *ajsv1.JobSpec {
	s := spec("late", tasks)
	if lateAfter > 0 {
		s.LateAfter = durationpb.New(lateAfter)
	}
	return s
}

func newLateHarness(t *testing.T, s *ajsv1.JobSpec) *harness {
	t.Helper()
	h := newHarness(t, s, nil)
	h.env.SetStartTime(lateStart)
	return h
}

// takes makes task id take d of workflow time, then log "<id> done" and
// return err.
func (h *harness) takes(id string, d time.Duration, err error) {
	h.env.OnActivity("jobs:"+id, mock.Anything, mock.Anything).After(d).Return(
		func(context.Context, TaskInput) (map[string]any, error) {
			h.store.log(id + " done")
			return nil, err
		})
}

// slowIndex makes the index write of task id's attempt with the given status
// take d of workflow time. Every other attempt write goes to the store as
// usual.
func (h *harness) slowIndex(id, status string, d time.Duration) {
	a := &Activities{Index: h.store}
	h.env.OnActivity(ActivityTaskAttempt, mock.Anything, mock.MatchedBy(func(u TaskAttemptUpdate) bool {
		return u.TaskID == id && u.Status == status
	})).After(d).Return(a.IndexTaskAttempt)
	h.env.OnActivity(ActivityTaskAttempt, mock.Anything, mock.Anything).Return(a.IndexTaskAttempt)
}

// slowCancelIndex makes the index write of task id's cancelled attempt take
// d of workflow time. Temporal's test environment resolves a cancelled
// activity at once, so this is how a task that is slow to acknowledge its
// cancel keeps shutdown draining. Every other attempt write goes to the
// store as usual.
func (h *harness) slowCancelIndex(id string, d time.Duration) {
	h.slowIndex(id, taskCancelled, d)
}

// scheduledAt sets the TemporalScheduledStartTime search attribute.
func (h *harness) scheduledAt(at time.Time) {
	h.t.Helper()
	key := temporal.NewSearchAttributeKeyTime("TemporalScheduledStartTime")
	if err := h.env.SetTypedSearchAttributesOnStart(temporal.NewSearchAttributes(key.ValueSet(at))); err != nil {
		h.t.Fatal(err)
	}
}

// wantLate checks the late writes: one with LateAt at, or none when at is
// zero.
func wantLate(t *testing.T, h *harness, at time.Time) {
	t.Helper()
	h.store.mu.Lock()
	late := slices.Clone(h.store.late)
	h.store.mu.Unlock()
	if at.IsZero() {
		if len(late) != 0 {
			t.Fatalf("late writes %+v, want none", late)
		}
		return
	}
	if len(late) != 1 || !late[0].LateAt.Equal(at) || late[0].NamespaceID != testNS || late[0].ID != testRun {
		t.Fatalf("late writes %+v, want one at %v", late, at)
	}
}

func TestLateRunFlaggedWhileRunning(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.takes("a", 5*time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, lateStart.Add(time.Minute))
	wantBefore(t, h, "run late", "a done")
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestRunOnTimeIsNotLate(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.takes("a", 30*time.Second, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, time.Time{})
	wantFinal(t, h, runs.StatusSucceeded, "")
}

// The task ends at the due time: the timer and the result land together,
// and the run is flagged before its final write whichever is handled first.
// The selector handles the timer, so this does not reach the check in finish
// (see TestSucceededRunPastDueWithTimerUnhandledIsLate).
func TestLateFlagWhenTimerAndResultLandTogether(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.takes("a", time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, lateStart.Add(time.Minute))
	wantBefore(t, h, "run late", "run succeeded")
}

// An optional task fails before the due time and the write that skips its
// dependent takes the main loop past it, so the timer is never handled and the
// run succeeds. Only the check before the final write can flag it.
func TestSucceededRunPastDueWithTimerUnhandledIsLate(t *testing.T) {
	sp := lateJob(time.Minute, pyTask("a", optional, retry(1, 0)), pyTask("b"), pyTask("other"))
	sp.Edges = []*ajsv1.Edge{edge("a", "b")}
	h := newLateHarness(t, sp)
	h.takes("a", 30*time.Second, temporal.NewNonRetryableApplicationError("boom", "ValueError", nil))
	h.takes("other", 5*time.Second, nil)
	h.slowIndex("b", taskSkipped, 40*time.Second) // main loop busy until 70s
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, lateStart.Add(time.Minute))
	wantBefore(t, h, "run late", "run succeeded")
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestScheduledRunMeasuredFromScheduledTime(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.trigger = runs.TriggerSchedule
	scheduled := lateStart.Add(-50 * time.Second)
	h.scheduledAt(scheduled)
	h.takes("a", 30*time.Second, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, scheduled.Add(time.Minute))
	wantBefore(t, h, "run late", "a done")
}

func TestScheduledRunAlreadyLate(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.trigger = runs.TriggerSchedule
	scheduled := lateStart.Add(-2 * time.Minute)
	h.scheduledAt(scheduled)
	h.takes("a", 30*time.Second, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, scheduled.Add(time.Minute))
	h.store.mu.Lock()
	events := slices.Clone(h.store.events)
	h.store.mu.Unlock()
	if i := slices.Index(events, "run started"); i < 0 || i+1 >= len(events) || events[i+1] != "run late" {
		t.Fatalf("want run late right after run started, events %v", events)
	}
}

func TestScheduledRunWithoutAttributeUsesStart(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.trigger = runs.TriggerSchedule
	h.takes("a", 5*time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, lateStart.Add(time.Minute))
}

// A retry from a task is measured from its own start, even when a
// scheduled time is around: only the schedule trigger reads it.
func TestRetryRunMeasuredFromOwnStart(t *testing.T) {
	s := lateJob(time.Minute,
		pyTask("fetch", withOutputs("text")),
		pyTask("summarize", fromOutput("text", "fetch", "text")),
	)
	s.Edges = []*ajsv1.Edge{edge("fetch", "summarize")}
	h := newLateHarness(t, s)
	withReuse(t, h, "summarize", map[string]map[string]any{"fetch": {"text": "reused"}})
	h.scheduledAt(lateStart.Add(-50 * time.Second))
	h.takes("summarize", 5*time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, lateStart.Add(time.Minute))
}

// A run whose required task fails before the due time but whose shutdown
// drains past it is late. Shutdown cancels the timer, so only the check
// before the final write can flag it.
func TestFailedRunDrainingPastDueIsLate(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a", retry(1, 0)), pyTask("b")))
	h.takes("a", 30*time.Second, temporal.NewNonRetryableApplicationError("boom", "ValueError", nil))
	h.takes("b", 5*time.Minute, nil)
	h.slowCancelIndex("b", time.Minute) // acknowledged at 90s
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantLate(t, h, lateStart.Add(time.Minute))
	wantBefore(t, h, "run late", "run failed")
	if f := h.store.final(); !f.FinishedAt.Equal(lateStart.Add(90 * time.Second)) {
		t.Fatalf("finished at %v, want start + 90s", f.FinishedAt.Sub(lateStart))
	}
	wantFinal(t, h, runs.StatusFailed, "task a failed: boom")
}

func TestCancelledBeforeDueAfterDrainIsNotLate(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a", retry(1, 0)), pyTask("b")))
	h.takes("a", 30*time.Second, temporal.NewNonRetryableApplicationError("boom", "ValueError", nil))
	h.takes("b", 5*time.Minute, nil)
	h.slowCancelIndex("b", 20*time.Second) // acknowledged at 50s
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantLate(t, h, time.Time{})
	if f := h.store.final(); !f.FinishedAt.Equal(lateStart.Add(50 * time.Second)) {
		t.Fatalf("finished at %v, want start + 50s", f.FinishedAt.Sub(lateStart))
	}
}

// A run started by an orchestrator without late runs keeps running without
// them after the upgrade.
func TestOldOrchestratorRunIgnoresLateAfter(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.env.OnGetVersion("ajs.late-after", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	h.takes("a", 5*time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, time.Time{})
}

func TestCancelBeforeDueIsNotLate(t *testing.T) {
	h := newLateHarness(t, lateJob(time.Minute, pyTask("a")))
	h.takes("a", 5*time.Minute, nil)
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, 30*time.Second)
	_, err := h.run()
	wantCanceled(t, err)
	wantLate(t, h, time.Time{})
	wantFinal(t, h, runs.StatusCancelled, "")
}

// Without late_after nothing is added; the replay test proves the history
// is unchanged.
func TestNoLateAfterAddsNothing(t *testing.T) {
	h := newLateHarness(t, lateJob(0, pyTask("a")))
	h.takes("a", 5*time.Minute, nil)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantLate(t, h, time.Time{})
}
