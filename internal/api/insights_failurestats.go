package api

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// GetFailureStats counts the failed runs created in [from, to) per job and
// local day, per local hour of the week, and per stored failure class. Runs
// the background classifier has not reached yet count as unclassified.
func (s *InsightsServer) GetFailureStats(ctx context.Context, req *connect.Request[ajsv1.GetFailureStatsRequest]) (*connect.Response[ajsv1.GetFailureStatsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	from, to, err := statsRange(m.GetFrom(), m.GetTo())
	if err != nil {
		return nil, err
	}
	tz, _, err := statsZone(m.GetTimeZone())
	if err != nil {
		return nil, err
	}
	var jobID *uuid.UUID
	if m.GetJobName() != "" {
		j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
		if err != nil {
			return nil, err
		}
		jobID = &j.ID
	}
	rows, err := s.q.GetFailureStats(ctx, db.GetFailureStatsParams{
		Tz: tz, NamespaceID: p.NamespaceID, FromTime: from, ToTime: to, JobID: jobID,
	})
	if err != nil {
		return nil, s.internalError(ctx, "get failure stats failed", err)
	}

	// The query orders each kind's rows as the response lists them.
	resp := &ajsv1.GetFailureStatsResponse{}
	for _, r := range rows {
		switch r.Kind {
		case "job_day":
			resp.ByJobDay = append(resp.ByJobDay, &ajsv1.JobDayFailures{JobName: r.JobName, Day: ts(r.DayStart), Failed: r.Failed})
		case "hour":
			resp.ByHourOfWeek = append(resp.ByHourOfWeek, &ajsv1.HourOfWeekFailures{Weekday: r.Weekday, Hour: r.Hour, Failed: r.Failed})
		case "class":
			if r.FailureClass < 0 {
				resp.Unclassified = r.Failed
				continue
			}
			resp.ByClass = append(resp.ByClass, &ajsv1.ClassFailures{FailureClass: ajsv1.FailureClass(r.FailureClass), Failed: r.Failed})
		case "total":
			resp.Total = r.Failed
		default:
			return nil, s.internalError(ctx, "failure stats row of unknown kind", fmt.Errorf("kind %q", r.Kind))
		}
	}
	return connect.NewResponse(resp), nil
}
