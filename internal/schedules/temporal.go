package schedules

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Scheduler writes schedules to Temporal. Apply and Delete are idempotent:
// each writes the full state, never a change relative to what is there.
type Scheduler interface {
	// Apply creates the schedule or replaces its spec, action, policy and
	// pause state.
	Apply(ctx context.Context, w Wanted) error
	// Delete removes the schedule. A missing schedule is not an error.
	Delete(ctx context.Context, scheduleID string) error
	// Exists reports whether Temporal has the schedule.
	Exists(ctx context.Context, scheduleID string) (bool, error)
	// NextTimes returns the next times the schedule will start a run, as
	// Temporal computes them; nil for a missing schedule.
	NextTimes(ctx context.Context, scheduleID string) ([]time.Time, error)
}

// TemporalScheduler implements Scheduler with the Temporal Go SDK. Scheduled
// workflows run RunJob on the orchestrator's task queue.
type TemporalScheduler struct {
	client    client.ScheduleClient
	taskQueue string
}

var _ Scheduler = (*TemporalScheduler)(nil)

// NewTemporalScheduler returns a Scheduler whose schedules start RunJob on
// taskQueue (default runs.DefaultTaskQueue).
func NewTemporalScheduler(c client.Client, taskQueue string) *TemporalScheduler {
	if taskQueue == "" {
		taskQueue = runs.DefaultTaskQueue
	}
	return &TemporalScheduler{client: c.ScheduleClient(), taskQueue: taskQueue}
}

func (t *TemporalScheduler) action(w Wanted) *client.ScheduleWorkflowAction {
	return &client.ScheduleWorkflowAction{
		// Temporal appends the scheduled time to this ID.
		ID:        w.ScheduleID,
		Workflow:  runs.WorkflowName,
		TaskQueue: t.taskQueue,
		Args: []any{runs.WorkflowInput{
			NamespaceID:  w.NamespaceID.String(),
			JobVersionID: w.JobVersionID.String(),
			Trigger:      runs.TriggerSchedule,
		}},
	}
}

func exactly(v int) []client.ScheduleRange { return []client.ScheduleRange{{Start: v, End: v}} }

// wholeDay is a skip entry's time of day. Temporal takes an unset hour,
// minute or second as 0, which would skip only midnight.
func wholeDay(c client.ScheduleCalendarSpec) client.ScheduleCalendarSpec {
	c.Hour = []client.ScheduleRange{{Start: 0, End: 23}}
	c.Minute = []client.ScheduleRange{{Start: 0, End: 59}}
	c.Second = []client.ScheduleRange{{Start: 0, End: 59}}
	return c
}

// spec is the Temporal spec of w. Without a calendar it is the cron
// expression alone, as it always was. With a calendar and a cron, cron
// times are skipped on weekend days and holidays, by local date, so the
// entries grow with holidays, not with runs. A business-day rule is one
// exact entry per run.
func spec(w Wanted) client.ScheduleSpec {
	s := client.ScheduleSpec{TimeZoneName: w.Timezone}
	if len(w.RunAt) > 0 || w.Cron == "" {
		for _, r := range w.RunAt {
			s.Calendars = append(s.Calendars, client.ScheduleCalendarSpec{
				Year: exactly(r.Date.Year), Month: exactly(int(r.Date.Month)), DayOfMonth: exactly(r.Date.Day),
				Hour: exactly(r.Hour), Minute: exactly(r.Minute), Second: exactly(0),
			})
		}
		return s
	}
	s.CronExpressions = []string{w.Cron}
	if len(w.Weekend) > 0 {
		days := make([]client.ScheduleRange, len(w.Weekend))
		for i, d := range w.Weekend {
			days[i] = client.ScheduleRange{Start: int(d), End: int(d)}
		}
		s.Skip = append(s.Skip, wholeDay(client.ScheduleCalendarSpec{DayOfWeek: days, Comment: "weekend"}))
	}
	for _, d := range w.SkipDates {
		s.Skip = append(s.Skip, wholeDay(client.ScheduleCalendarSpec{
			Year: exactly(d.Year), Month: exactly(int(d.Month)), DayOfMonth: exactly(d.Day), Comment: "holiday",
		}))
	}
	return s
}

// Apply creates the schedule, or updates it when it exists.
func (t *TemporalScheduler) Apply(ctx context.Context, w Wanted) error {
	overlap, err := OverlapToTemporal(w.Overlap)
	if err != nil {
		return err
	}
	_, err = t.client.Create(ctx, client.ScheduleOptions{
		ID:      w.ScheduleID,
		Spec:    spec(w),
		Action:  t.action(w),
		Overlap: overlap,
		Paused:  w.Paused,
		Note:    w.Note,
	})
	if err == nil {
		return nil
	}
	if !errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		return fmt.Errorf("create schedule: %w", err)
	}
	h := t.client.GetHandle(ctx, w.ScheduleID)
	if w.Paused {
		// Pause before the new spec goes in, so it can never fire in between.
		// Pausing a paused schedule only updates its note.
		if err := h.Pause(ctx, client.SchedulePauseOptions{Note: w.Note}); err != nil {
			return fmt.Errorf("pause schedule: %w", err)
		}
	}
	err = h.Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(in client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			s := in.Description.Schedule
			sp := spec(w)
			s.Spec = &sp
			s.Action = t.action(w)
			if s.Policy == nil {
				s.Policy = &client.SchedulePolicies{}
			}
			s.Policy.Overlap = overlap
			if s.State == nil {
				s.State = &client.ScheduleState{}
			}
			s.State.Paused = w.Paused
			s.State.Note = w.Note
			return &client.ScheduleUpdate{Schedule: &s}, nil
		},
	})
	if err != nil {
		return fmt.Errorf("update schedule: %w", err)
	}
	// Make sure the pause state is what we want even if the server keeps the
	// old state on update.
	desc, err := h.Describe(ctx)
	if err != nil {
		return fmt.Errorf("describe schedule: %w", err)
	}
	if desc.Schedule.State == nil || desc.Schedule.State.Paused == w.Paused {
		return nil
	}
	if w.Paused {
		err = h.Pause(ctx, client.SchedulePauseOptions{Note: w.Note})
	} else {
		err = h.Unpause(ctx, client.ScheduleUnpauseOptions{Note: w.Note})
	}
	if err != nil {
		return fmt.Errorf("set schedule pause state: %w", err)
	}
	return nil
}

// Delete removes the schedule.
func (t *TemporalScheduler) Delete(ctx context.Context, scheduleID string) error {
	err := t.client.GetHandle(ctx, scheduleID).Delete(ctx)
	var nf *serviceerror.NotFound
	if err == nil || errors.As(err, &nf) {
		return nil
	}
	return fmt.Errorf("delete schedule: %w", err)
}

// Exists reports whether the schedule exists.
func (t *TemporalScheduler) Exists(ctx context.Context, scheduleID string) (bool, error) {
	_, err := t.client.GetHandle(ctx, scheduleID).Describe(ctx)
	var nf *serviceerror.NotFound
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &nf):
		return false, nil
	default:
		return false, fmt.Errorf("describe schedule: %w", err)
	}
}

// NextTimes returns the schedule's next action times.
func (t *TemporalScheduler) NextTimes(ctx context.Context, scheduleID string) ([]time.Time, error) {
	d, err := t.client.GetHandle(ctx, scheduleID).Describe(ctx)
	var nf *serviceerror.NotFound
	switch {
	case errors.As(err, &nf):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("describe schedule: %w", err)
	}
	return d.Info.NextActionTimes, nil
}
