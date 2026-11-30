package api

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

// Limits of ListJobSummaries.
const (
	defaultRecentRuns    = 25
	maxRecentRuns        = 100
	defaultSummaryPage   = 100
	maxSummaryPage       = 500
	defaultSummaryWindow = 30 * 24 * time.Hour
)

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// ListJobSummaries returns one page of the namespace's jobs, by name, with
// what the Jobs list shows for each.
func (s *InsightsServer) ListJobSummaries(ctx context.Context, req *connect.Request[ajsv1.ListJobSummariesRequest]) (*connect.Response[ajsv1.ListJobSummariesResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	perJob := m.GetRecentRuns()
	switch {
	case perJob < 0 || perJob > maxRecentRuns:
		return nil, invalidArgument("recent_runs must be between 0 and %d", maxRecentRuns)
	case perJob == 0:
		perJob = defaultRecentRuns
	}
	size := m.GetPageSize()
	switch {
	case size < 0:
		return nil, invalidArgument("page_size must not be negative")
	case size == 0:
		size = defaultSummaryPage
	case size > maxSummaryPage:
		size = maxSummaryPage
	}
	statuses := make([]string, 0, len(m.GetLatestStatuses()))
	for _, st := range m.GetLatestStatuses() {
		v, ok := runStatusFromProto[st]
		if !ok {
			return nil, invalidArgument("latest_statuses has an unknown status")
		}
		statuses = append(statuses, v)
	}
	cur, _, err := decodeCursor(m.GetPageToken())
	if err != nil {
		return nil, err
	}
	now := s.now()
	from := now.Add(-defaultSummaryWindow)
	if m.GetRangeFrom() != nil {
		from = m.GetRangeFrom().AsTime()
	}
	pattern := ""
	if m.GetNameContains() != "" {
		pattern = "%" + likeEscaper.Replace(m.GetNameContains()) + "%"
	}

	rows, err := s.q.ListJobsForSummary(ctx, db.ListJobsForSummaryParams{
		NamespaceID: p.NamespaceID, AfterName: cur.Name, NamePattern: pattern, LatestStatuses: statuses,
		HasSchedule: pgtype.Bool{Bool: m.GetHasSchedule(), Valid: m.HasSchedule != nil},
		RowLimit:    size + 1,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list jobs failed", err)
	}
	resp := &ajsv1.ListJobSummariesResponse{Jobs: []*ajsv1.JobSummary{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		resp.NextPageToken = encodeCursor(cursor{Name: rows[len(rows)-1].Name})
	}
	if len(rows) == 0 {
		return connect.NewResponse(resp), nil
	}

	ids := make([]uuid.UUID, len(rows))
	byID := make(map[uuid.UUID]*ajsv1.JobSummary, len(rows))
	anySchedule := false
	for i, r := range rows {
		ids[i] = r.ID
		js := &ajsv1.JobSummary{Name: r.Name, LatestVersion: r.LatestVersion, RecentRuns: []*ajsv1.RunBrief{}}
		byID[r.ID] = js
		resp.Jobs = append(resp.Jobs, js)
		anySchedule = anySchedule || r.HasSchedule
	}

	if err := s.fillRecentRuns(ctx, p.NamespaceID, ids, perJob, now, byID); err != nil {
		return nil, err
	}
	counts, err := s.q.CountRunOutcomesForJobs(ctx, db.CountRunOutcomesForJobsParams{
		NamespaceID: p.NamespaceID, FromTime: from, JobIds: ids,
	})
	if err != nil {
		return nil, s.internalError(ctx, "count run outcomes failed", err)
	}
	for _, c := range counts {
		if js := byID[c.JobID]; js != nil {
			js.Succeeded, js.Failed, js.Cancelled = c.Succeeded, c.Failed, c.Cancelled
		}
	}
	if anySchedule {
		if err := s.fillSchedules(ctx, p.NamespaceID, ids, byID); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(resp), nil
}

func (s *InsightsServer) fillRecentRuns(ctx context.Context, nsID uuid.UUID, ids []uuid.UUID, perJob int32, now time.Time, byID map[uuid.UUID]*ajsv1.JobSummary) error {
	runs, err := s.q.ListRecentRunsForJobs(ctx, db.ListRecentRunsForJobsParams{NamespaceID: nsID, JobIds: ids, PerJob: perJob})
	if err != nil {
		return s.internalError(ctx, "list recent runs failed", err)
	}
	for _, r := range runs {
		js := byID[r.JobID]
		if js == nil {
			continue
		}
		b := &ajsv1.RunBrief{
			Id: r.ID.String(), Status: runStatusToProto[r.Status], CreatedAt: ts(r.CreatedAt), Late: r.Late,
		}
		if r.StartedAt.Valid {
			b.StartedAt = ts(r.StartedAt.Time)
			end := now
			if r.FinishedAt.Valid {
				b.FinishedAt = ts(r.FinishedAt.Time)
				end = r.FinishedAt.Time
			}
			b.Duration = durationpb.New(max(end.Sub(r.StartedAt.Time), 0))
		}
		js.RecentRuns = append(js.RecentRuns, b)
	}
	return nil
}

// fillSchedules sets the schedule and next run of the jobs that have one.
// Each distinct calendar is loaded once.
func (s *InsightsServer) fillSchedules(ctx context.Context, nsID uuid.UUID, ids []uuid.UUID, byID map[uuid.UUID]*ajsv1.JobSummary) error {
	rows, err := s.q.ListSchedulesForJobs(ctx, db.ListSchedulesForJobsParams{NamespaceID: nsID, JobIds: ids})
	if err != nil {
		return s.internalError(ctx, "list schedules failed", err)
	}
	cals := s.newCalendarCache(nsID)
	for _, r := range rows {
		row := r.JobSchedule
		cal, data, err := cals.forRow(ctx, row)
		if err != nil {
			return err
		}
		js := byID[row.JobID]
		if js == nil {
			continue
		}
		view, w, err := s.scheduleView(ctx, row, js.Name, r.JobVersion, cal, data)
		if err != nil {
			return err
		}
		js.Schedule = view
		if row.Paused || view.NextRunTimesUnavailable {
			continue
		}
		next, err := s.upcomingRuns(w, 1)
		if err != nil {
			s.logger.WarnContext(ctx, "next run unavailable", "schedule_id", row.TemporalScheduleID, "error", err)
			view.NextRunTimesUnavailable = true
			continue
		}
		if len(next) > 0 {
			js.NextRunAt = timestamppb.New(next[0])
		}
	}
	return nil
}

// calendarCache loads each distinct calendar of a request once.
type calendarCache struct {
	s    *InsightsServer
	nsID uuid.UUID
	m    map[uuid.UUID]*cachedCalendar
}

type cachedCalendar struct {
	row  db.Calendar
	data *schedules.CalendarData
}

func (s *InsightsServer) newCalendarCache(nsID uuid.UUID) *calendarCache {
	return &calendarCache{s: s, nsID: nsID, m: map[uuid.UUID]*cachedCalendar{}}
}

// forRow returns the calendar of the schedule row and its holidays; both
// are nil when the row has none. The data is nil when it cannot be loaded.
func (c *calendarCache) forRow(ctx context.Context, row db.JobSchedule) (*db.Calendar, *schedules.CalendarData, error) {
	if row.CalendarID == nil {
		return nil, nil, nil
	}
	l, ok := c.m[*row.CalendarID]
	if !ok {
		cal, err := c.s.q.GetCalendarByID(ctx, db.GetCalendarByIDParams{NamespaceID: c.nsID, ID: *row.CalendarID})
		if err != nil {
			return nil, nil, c.s.internalError(ctx, "get schedule calendar failed", err)
		}
		l = &cachedCalendar{row: cal, data: c.s.loadCalendarData(ctx, c.nsID, cal.ID)}
		c.m[*row.CalendarID] = l
	}
	return &l.row, l.data, nil
}
