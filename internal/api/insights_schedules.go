package api

import (
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

// Limits of ListSchedules. 32 days rather than 31 so a local month with a
// fall-back hour (745 h) always fits.
const (
	maxScheduleWindow = 768 * time.Hour
	maxListedSchedule = 1000
)

// ListSchedules returns every schedule of the namespace, by job name, with
// its run times in the window and its next run from now.
func (s *InsightsServer) ListSchedules(ctx context.Context, req *connect.Request[ajsv1.ListSchedulesRequest]) (*connect.Response[ajsv1.ListSchedulesResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	from := now
	if req.Msg.GetFrom() != nil {
		from = req.Msg.GetFrom().AsTime()
	}
	if req.Msg.GetTo() == nil {
		return nil, invalidArgument("to is required")
	}
	to := req.Msg.GetTo().AsTime()
	switch {
	case !to.After(from):
		return nil, invalidArgument("to must be after from")
	case to.Sub(from) > maxScheduleWindow:
		return nil, invalidArgument("the window must not be longer than %d hours", int(maxScheduleWindow/time.Hour))
	}
	// Past runs are on the Runs page.
	start := from
	if now.After(start) {
		start = now
	}

	rows, err := s.q.ListNamespaceSchedules(ctx, p.NamespaceID)
	if err != nil {
		return nil, s.internalError(ctx, "list schedules failed", err)
	}
	if len(rows) > maxListedSchedule {
		rows = rows[:maxListedSchedule]
	}
	resp := &ajsv1.ListSchedulesResponse{Schedules: make([]*ajsv1.ScheduledJob, 0, len(rows))}
	cals := s.newCalendarCache(p.NamespaceID)
	for _, r := range rows {
		row := r.JobSchedule
		cal, data, err := cals.forRow(ctx, row)
		if err != nil {
			return nil, err
		}
		view, w, err := s.scheduleView(ctx, row, r.JobName, r.JobVersion, cal, data)
		if err != nil {
			return nil, err
		}
		out := &ajsv1.ScheduledJob{Schedule: view, RunTimes: []*timestamppb.Timestamp{}, RunDates: []string{}, Holidays: []*ajsv1.Holiday{}}
		resp.Schedules = append(resp.Schedules, out)
		out.Holidays = holidaysInWindow(data, row.Timezone, start, to, out.Holidays)
		if row.Paused || view.NextRunTimesUnavailable {
			continue
		}
		// The next run from now, wherever the window is.
		next, err := s.upcomingRuns(w, 1)
		if err != nil {
			s.logger.WarnContext(ctx, "next run unavailable", "schedule_id", row.TemporalScheduleID, "error", err)
			view.NextRunTimesUnavailable = true
			continue
		}
		for _, t := range next {
			view.NextRunTimes = append(view.NextRunTimes, timestamppb.New(t))
		}
		if !start.Before(to) {
			continue
		}
		if err := fillRunTimes(out, w, start, to); err != nil {
			s.logger.WarnContext(ctx, "schedule run times unavailable", "schedule_id", row.TemporalScheduleID, "error", err)
			view.NextRunTimesUnavailable = true
			out.RunTimes, out.RunDates, out.Truncated = []*timestamppb.Timestamp{}, []string{}, false
		}
	}
	return connect.NewResponse(resp), nil
}

func fillRunTimes(out *ajsv1.ScheduledJob, w schedules.Wanted, from, to time.Time) error {
	times, truncated, err := schedules.RunTimes(w, from, to, schedules.MaxRunTimes)
	if err != nil {
		return err
	}
	dates, err := schedules.RunDates(w, from, to)
	if err != nil {
		return err
	}
	for _, t := range times {
		out.RunTimes = append(out.RunTimes, timestamppb.New(t))
	}
	for _, d := range dates {
		out.RunDates = append(out.RunDates, d.String())
	}
	out.Truncated = truncated
	return nil
}

// holidaysInWindow appends the holidays of data dated, in the zone, from the
// day of from to the day of the last instant before to. data may be nil.
func holidaysInWindow(data *schedules.CalendarData, zone string, from, to time.Time, out []*ajsv1.Holiday) []*ajsv1.Holiday {
	if data == nil {
		return out
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return out
	}
	civil := func(t time.Time) calendar.Date {
		y, m, d := t.In(loc).Date()
		return calendar.Date{Year: y, Month: m, Day: d}
	}
	first, last := civil(from), civil(to.Add(-time.Nanosecond))
	hs := slices.Clone(data.Holidays)
	slices.SortFunc(hs, func(a, b calendar.Holiday) int { return strings.Compare(a.Date.String(), b.Date.String()) })
	for _, h := range hs {
		if !h.Date.Before(first) && !last.Before(h.Date) {
			out = append(out, &ajsv1.Holiday{Date: h.Date.String(), Name: h.Name})
		}
	}
	return out
}
