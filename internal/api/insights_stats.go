package api

import (
	"context"
	"math"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// Limits of GetRunStats.
const (
	maxStatsRange   = 400 * 24 * time.Hour
	maxStatsBuckets = 400
)

// statsBucketNames maps a bucket size to its date_trunc field.
var statsBucketNames = map[ajsv1.StatsBucket]string{
	ajsv1.StatsBucket_STATS_BUCKET_HOUR:  "hour",
	ajsv1.StatsBucket_STATS_BUCKET_DAY:   "day",
	ajsv1.StatsBucket_STATS_BUCKET_WEEK:  "week",
	ajsv1.StatsBucket_STATS_BUCKET_MONTH: "month",
}

// truncateBucket is the start of the bucket holding t, in t's location.
func truncateBucket(t time.Time, b ajsv1.StatsBucket) time.Time {
	y, m, d := t.Date()
	loc := t.Location()
	switch b {
	case ajsv1.StatsBucket_STATS_BUCKET_HOUR:
		return time.Date(y, m, d, t.Hour(), 0, 0, 0, loc)
	case ajsv1.StatsBucket_STATS_BUCKET_WEEK:
		// ISO weeks start on Monday; Sunday is weekday 0.
		back := (int(t.Weekday()) + 6) % 7
		return time.Date(y, m, d-back, 0, 0, 0, 0, loc)
	case ajsv1.StatsBucket_STATS_BUCKET_MONTH:
		return time.Date(y, m, 1, 0, 0, 0, 0, loc)
	default:
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}
}

// nextBucket is the start of the bucket after the one starting at t.
func nextBucket(t time.Time, b ajsv1.StatsBucket) time.Time {
	switch b {
	case ajsv1.StatsBucket_STATS_BUCKET_HOUR:
		return t.Add(time.Hour)
	case ajsv1.StatsBucket_STATS_BUCKET_WEEK:
		return t.AddDate(0, 0, 7)
	case ajsv1.StatsBucket_STATS_BUCKET_MONTH:
		return t.AddDate(0, 1, 0)
	default:
		return t.AddDate(0, 0, 1)
	}
}

// GetRunStats counts the runs created in [from, to) per bucket and in total.
func (s *InsightsServer) GetRunStats(ctx context.Context, req *connect.Request[ajsv1.GetRunStatsRequest]) (*connect.Response[ajsv1.GetRunStatsResponse], error) {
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
	name, ok := statsBucketNames[m.GetBucket()]
	if !ok {
		return nil, invalidArgument("bucket is required")
	}
	tz := m.GetTimeZone()
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, invalidArgument("time_zone is not an IANA zone")
	}

	// Every bucket from the one holding from to the one holding the instant before to.
	var starts []time.Time
	for st := truncateBucket(from.In(loc), m.GetBucket()); st.Before(to); st = nextBucket(st, m.GetBucket()) {
		if len(starts) == maxStatsBuckets {
			return nil, invalidArgument("the range holds more than %d buckets", maxStatsBuckets)
		}
		starts = append(starts, st)
	}

	var jobID *uuid.UUID
	if m.GetJobName() != "" {
		j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
		if err != nil {
			return nil, err
		}
		jobID = &j.ID
	}
	rows, err := s.q.GetRunStats(ctx, db.GetRunStatsParams{
		Tz: tz, Bucket: name, NamespaceID: p.NamespaceID, FromTime: from, ToTime: to, JobID: jobID,
	})
	if err != nil {
		return nil, s.internalError(ctx, "get run stats failed", err)
	}

	resp := &ajsv1.GetRunStatsResponse{Buckets: make([]*ajsv1.RunStats, len(starts)), Total: &ajsv1.RunStats{}}
	index := make(map[int64]int, len(starts))
	for i, st := range starts {
		resp.Buckets[i] = &ajsv1.RunStats{Start: ts(st)}
		index[st.UnixNano()] = i
	}
	for _, r := range rows {
		if r.IsTotal {
			resp.Total = runStatsFromRow(r, false)
			continue
		}
		if i, ok := index[r.BucketStart.UnixNano()]; ok {
			resp.Buckets[i] = runStatsFromRow(r, true)
		}
	}
	return connect.NewResponse(resp), nil
}

func runStatsFromRow(r db.GetRunStatsRow, withStart bool) *ajsv1.RunStats {
	out := &ajsv1.RunStats{
		Pending: r.Pending, Running: r.Running, Cancelling: r.Cancelling,
		Succeeded: r.Succeeded, Failed: r.Failed, Cancelled: r.Cancelled, Late: r.Late,
		InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CostPusd: r.CostPusd,
		CostIncomplete: r.CostIncomplete,
	}
	if withStart {
		out.Start = ts(r.BucketStart)
	}
	// The query reports -1 when no succeeded run has a duration.
	if r.DurationP50Seconds >= 0 {
		out.DurationP50 = durationpb.New(time.Duration(math.Round(r.DurationP50Seconds * float64(time.Second))))
		out.DurationP95 = durationpb.New(time.Duration(math.Round(r.DurationP95Seconds * float64(time.Second))))
	}
	return out
}
