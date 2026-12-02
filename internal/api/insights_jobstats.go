package api

import (
	"context"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// GetJobStats returns per-job statistics of the runs created in [from, to),
// ordered by job name, with the p50 of the previous period of equal length
// when both periods have at least minPreviousRuns succeeded runs. Nothing is
// bucketed, so the time zone is only validated.
func (s *InsightsServer) GetJobStats(ctx context.Context, req *connect.Request[ajsv1.GetJobStatsRequest]) (*connect.Response[ajsv1.GetJobStatsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	from, to, err := statsRange(m.GetFrom(), m.GetTo())
	if err != nil {
		return nil, err
	}
	if _, _, err := statsZone(m.GetTimeZone()); err != nil {
		return nil, err
	}
	rows, err := s.q.GetJobStats(ctx, db.GetJobStatsParams{
		NamespaceID: p.NamespaceID, FromTime: from, ToTime: to, PrevFrom: from.Add(-to.Sub(from)),
	})
	if err != nil {
		return nil, s.internalError(ctx, "get job stats failed", err)
	}

	resp := &ajsv1.GetJobStatsResponse{Jobs: make([]*ajsv1.JobStats, len(rows))}
	for i, r := range rows {
		st := &ajsv1.JobStats{
			JobName: r.JobName, Runs: r.Runs, Failed: r.Failed,
			DurationP50: secondsDuration(r.DurationP50Seconds), DurationP95: secondsDuration(r.DurationP95Seconds),
			InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CostPusd: r.CostPusd, CostIncomplete: r.CostIncomplete,
		}
		if r.Succeeded >= minPreviousRuns && r.PreviousSucceeded >= minPreviousRuns {
			st.PreviousP50 = secondsDuration(r.PreviousP50Seconds)
		}
		resp.Jobs[i] = st
	}
	return connect.NewResponse(resp), nil
}
