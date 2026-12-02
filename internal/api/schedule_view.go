package api

import (
	"context"
	"time"

	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

// scheduleView builds every field of a JobSchedule except next_run_times,
// and returns the Wanted to compute them from. cal is the row's calendar
// (nil without one) and data its holidays, loaded with loadCalendarData.
// When the run times cannot be worked out, the view has
// next_run_times_unavailable set and the Wanted is zero: callers check that
// before using it.
func (h *handlers) scheduleView(ctx context.Context, row db.JobSchedule, jobName string, version int32, cal *db.Calendar, data *schedules.CalendarData) (*ajsv1.JobSchedule, schedules.Wanted, error) {
	out := &ajsv1.JobSchedule{
		JobName:            jobName,
		JobVersion:         version,
		Cron:               row.Cron,
		Timezone:           row.Timezone,
		Overlap:            schedules.OverlapToProto(row.Overlap),
		Paused:             row.Paused,
		PauseNote:          row.PauseNote,
		SyncPending:        row.SyncedGeneration < row.Generation,
		TemporalScheduleId: row.TemporalScheduleID,
		UpdatedAt:          ts(row.UpdatedAt),
	}
	spec := schedules.Spec{Cron: row.Cron, Timezone: row.Timezone}
	if cal != nil {
		spec.Calendar, out.Calendar = cal.Name, cal.Name
		if row.BusinessDayN.Valid {
			hour, minute, err := schedules.ParseAt(row.BusinessDayAt.String)
			if err != nil {
				return nil, schedules.Wanted{}, h.internalError(ctx, "read schedule failed", err)
			}
			spec.BusinessDay = &schedules.BusinessDay{N: int(row.BusinessDayN.Int16), Hour: hour, Minute: minute}
			out.BusinessDay = &ajsv1.BusinessDay{N: int32(row.BusinessDayN.Int16), At: row.BusinessDayAt.String}
		}
		out.CoverageWarning = coverageWarning(*cal, row.Timezone)
	}
	out.Description = schedules.Describe(spec)

	w, _, err := schedules.BuildWanted(row, data, h.now())
	if err != nil {
		h.logger.WarnContext(ctx, "next run times unavailable", "schedule_id", row.TemporalScheduleID, "error", err)
		out.NextRunTimesUnavailable = true
		return out, schedules.Wanted{}, nil
	}
	return out, w, nil
}

// loadCalendarData loads a calendar's holidays from yesterday in UTC, which
// is before today in every time zone. nil when it cannot be loaded: the
// schedule then has no run times.
func (h *handlers) loadCalendarData(ctx context.Context, nsID, calID uuid.UUID) *schedules.CalendarData {
	y, m, d := h.now().UTC().AddDate(0, 0, -1).Date()
	data, err := schedules.LoadCalendar(ctx, h.q, nsID, calID, calendar.Date{Year: y, Month: m, Day: d})
	if err != nil {
		h.logger.WarnContext(ctx, "load schedule calendar failed", "calendar_id", calID.String(), "error", err)
		return nil
	}
	return &data
}

// upcomingRuns is the schedule's upcoming run times (at most limit) within
// the next 400 days.
func (h *handlers) upcomingRuns(w schedules.Wanted, limit int) ([]time.Time, error) {
	now := h.now()
	times, _, err := schedules.RunTimes(w, now, now.Add(nextRunWindow), limit)
	return times, err
}
