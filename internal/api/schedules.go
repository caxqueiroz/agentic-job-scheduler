package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

const maxPauseNoteBytes = 1000

// ScheduleServer implements ajs.v1.ScheduleService.
type ScheduleServer struct{ *handlers }

var _ ajsv1connect.ScheduleServiceHandler = (*ScheduleServer)(nil)

// syncSchedule applies the job's schedule row to Temporal after a write.
// A failure is left to the reconciler: the change is already recorded.
func (h *handlers) syncSchedule(ctx context.Context, nsID, jobID uuid.UUID) {
	if h.schedules == nil {
		return
	}
	// The syncer logs and records the failure.
	_ = h.schedules.Sync(ctx, nsID, jobID)
}

// schedule returns the job's schedule; NotFound when it has none.
func (h *handlers) schedule(ctx context.Context, j db.Job) (*ajsv1.JobSchedule, error) {
	row, err := h.q.GetSchedule(ctx, db.GetScheduleParams{NamespaceID: j.NamespaceID, JobID: j.ID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.Deleted) {
		return nil, notFound("schedule")
	}
	if err != nil {
		return nil, h.internalError(ctx, "get schedule failed", err)
	}
	v, err := h.q.GetJobVersionByID(ctx, db.GetJobVersionByIDParams{NamespaceID: j.NamespaceID, ID: row.JobVersionID})
	if err != nil {
		return nil, h.internalError(ctx, "get scheduled version failed", err)
	}
	var cal *db.Calendar
	var data *schedules.CalendarData
	if row.CalendarID != nil {
		c, err := h.q.GetCalendarByID(ctx, db.GetCalendarByIDParams{NamespaceID: j.NamespaceID, ID: *row.CalendarID})
		if err != nil {
			return nil, h.internalError(ctx, "get schedule calendar failed", err)
		}
		cal = &c
		data = h.loadCalendarData(ctx, j.NamespaceID, c.ID)
	}
	out, w, err := h.scheduleView(ctx, row, j.Name, v.Version, cal, data)
	if err != nil {
		return nil, err
	}
	if !row.Paused && !out.NextRunTimesUnavailable {
		next, err := h.upcomingRuns(w, maxNextRunTimes)
		if err != nil {
			h.logger.WarnContext(ctx, "next run times unavailable", "schedule_id", row.TemporalScheduleID, "error", err)
			out.NextRunTimesUnavailable = true
		}
		for _, t := range next {
			out.NextRunTimes = append(out.NextRunTimes, timestamppb.New(t))
		}
	}
	return out, nil
}

const (
	// maxNextRunTimes is how many upcoming run times a schedule shows.
	maxNextRunTimes = 20
	// nextRunWindow is how far ahead they are looked for.
	nextRunWindow = 400 * 24 * time.Hour
)

// coverageWarning is the schedule's warning about cal's holiday list,
// with today taken in the schedule's time zone.
func coverageWarning(cal db.Calendar, tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	y, m, d := time.Now().In(loc).Date()
	var through *calendar.Date
	if cal.HolidaysThrough.Valid {
		ty, tm, td := cal.HolidaysThrough.Time.Date()
		through = &calendar.Date{Year: ty, Month: tm, Day: td}
	}
	return schedules.CoverageWarning(cal.Name, through, calendar.Date{Year: y, Month: m, Day: d})
}

// GetSchedule returns a job's schedule.
func (s *ScheduleServer) GetSchedule(ctx context.Context, req *connect.Request[ajsv1.GetScheduleRequest]) (*connect.Response[ajsv1.GetScheduleResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	out, err := s.schedule(ctx, j)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetScheduleResponse{Schedule: out}), nil
}

// PauseSchedule stops a schedule from starting runs.
func (s *ScheduleServer) PauseSchedule(ctx context.Context, req *connect.Request[ajsv1.PauseScheduleRequest]) (*connect.Response[ajsv1.PauseScheduleResponse], error) {
	if len(req.Msg.GetNote()) > maxPauseNoteBytes {
		return nil, invalidArgument("note is longer than %d bytes", maxPauseNoteBytes)
	}
	out, err := s.setPaused(ctx, req.Msg.GetJobName(), true, req.Msg.GetNote())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.PauseScheduleResponse{Schedule: out}), nil
}

// ResumeSchedule lets a paused schedule start runs again.
func (s *ScheduleServer) ResumeSchedule(ctx context.Context, req *connect.Request[ajsv1.ResumeScheduleRequest]) (*connect.Response[ajsv1.ResumeScheduleResponse], error) {
	out, err := s.setPaused(ctx, req.Msg.GetJobName(), false, "")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.ResumeScheduleResponse{Schedule: out}), nil
}

func (s *ScheduleServer) setPaused(ctx context.Context, jobName string, paused bool, note string) (*ajsv1.JobSchedule, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, jobName)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.SetSchedulePaused(ctx, db.SetSchedulePausedParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, Paused: paused, PauseNote: note,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("schedule")
		}
		return nil, s.internalError(ctx, "set schedule paused failed", err)
	}
	s.syncSchedule(ctx, p.NamespaceID, j.ID)
	s.logger.InfoContext(ctx, "schedule pause changed", "namespace_id", p.NamespaceID.String(),
		"job", j.Name, "paused", paused)
	return s.schedule(ctx, j)
}
