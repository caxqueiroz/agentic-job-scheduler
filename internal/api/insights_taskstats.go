package api

import (
	"context"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// minPreviousRuns is the number of runs of a task each period needs before
// previous_p50 is reported.
const minPreviousRuns = 5

// secondsDuration converts a duration column in seconds; -1 means none.
func secondsDuration(sec float64) *durationpb.Duration {
	if sec < 0 {
		return nil
	}
	return durationpb.New(time.Duration(sec * float64(time.Second)))
}

// GetTaskStats returns per-task statistics of a job's runs created in
// [from, to), with the p50 of the previous period of equal length. The SQL
// does the aggregation; this only applies the threshold and the order.
func (s *InsightsServer) GetTaskStats(ctx context.Context, req *connect.Request[ajsv1.GetTaskStatsRequest]) (*connect.Response[ajsv1.GetTaskStatsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.GetFrom() == nil || m.GetTo() == nil {
		return nil, invalidArgument("from and to are required")
	}
	from, to := m.GetFrom().AsTime(), m.GetTo().AsTime()
	switch {
	case !to.After(from):
		return nil, invalidArgument("to must be after from")
	case to.Sub(from) > maxStatsRange:
		return nil, invalidArgument("the range must not exceed 400 days")
	}
	j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.GetTaskStats(ctx, db.GetTaskStatsParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, FromTime: from, ToTime: to, PrevFrom: from.Add(-to.Sub(from)),
	})
	if err != nil {
		return nil, s.internalError(ctx, "get task stats failed", err)
	}

	type entry struct {
		stats *ajsv1.TaskStats
		p50   float64
	}
	var list []entry
	for _, r := range rows {
		if r.Runs == 0 {
			continue // the task ran only in the previous period
		}
		st := &ajsv1.TaskStats{
			TaskId: r.TaskID, Runs: r.Runs, Failed: r.Failed,
			DurationP50: secondsDuration(r.DurationP50Seconds), DurationP95: secondsDuration(r.DurationP95Seconds),
			InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CostPusd: r.CostPusd, CostIncomplete: r.CostIncomplete,
		}
		if r.Runs >= minPreviousRuns && r.PreviousRuns >= minPreviousRuns {
			st.PreviousP50 = secondsDuration(r.PreviousP50Seconds)
		}
		list = append(list, entry{st, r.DurationP50Seconds})
	}
	// Slowest first; tasks without a p50 (-1) last, then by task_id.
	slices.SortFunc(list, func(a, b entry) int {
		switch {
		case (a.p50 < 0) != (b.p50 < 0):
			if a.p50 < 0 {
				return 1
			}
			return -1
		case a.p50 != b.p50:
			if a.p50 > b.p50 {
				return -1
			}
			return 1
		}
		return strings.Compare(a.stats.TaskId, b.stats.TaskId)
	})
	resp := &ajsv1.GetTaskStatsResponse{Tasks: make([]*ajsv1.TaskStats, len(list))}
	for i, e := range list {
		resp.Tasks[i] = e.stats
	}
	return connect.NewResponse(resp), nil
}
