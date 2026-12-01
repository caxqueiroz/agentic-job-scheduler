package api

import (
	"context"
	"fmt"
	"math"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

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

// Buckets are keyed by their wall-clock start in the zone, as the SQL
// truncates local time: a repeated hour is one bucket and a skipped hour has
// none. wall is that start as a UTC time carrying the local clock fields.

// wallOf returns t's local clock fields as a UTC time.
func wallOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), 0, time.UTC)
}

// truncateWall is the wall-clock start of the bucket holding the wall time w.
func truncateWall(w time.Time, b ajsv1.StatsBucket) time.Time {
	y, m, d := w.Date()
	switch b {
	case ajsv1.StatsBucket_STATS_BUCKET_HOUR:
		return time.Date(y, m, d, w.Hour(), 0, 0, 0, time.UTC)
	case ajsv1.StatsBucket_STATS_BUCKET_WEEK:
		// ISO weeks start on Monday; Sunday is weekday 0.
		back := (int(w.Weekday()) + 6) % 7
		return time.Date(y, m, d-back, 0, 0, 0, 0, time.UTC)
	case ajsv1.StatsBucket_STATS_BUCKET_MONTH:
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	default:
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
}

// nextWall is the wall-clock start of the bucket after the one starting at w.
func nextWall(w time.Time, b ajsv1.StatsBucket) time.Time {
	switch b {
	case ajsv1.StatsBucket_STATS_BUCKET_HOUR:
		return w.Add(time.Hour)
	case ajsv1.StatsBucket_STATS_BUCKET_WEEK:
		return w.AddDate(0, 0, 7)
	case ajsv1.StatsBucket_STATS_BUCKET_MONTH:
		return w.AddDate(0, 1, 0)
	default:
		return w.AddDate(0, 0, 1)
	}
}

// statsRange validates the [from, to) window every aggregate RPC takes: both
// ends are required, to is after from, and the range is at most 400 days.
func statsRange(fromTS, toTS *timestamppb.Timestamp) (from, to time.Time, err error) {
	if fromTS == nil || toTS == nil {
		return from, to, invalidArgument("from and to are required")
	}
	from, to = fromTS.AsTime(), toTS.AsTime()
	switch {
	case !to.After(from):
		return from, to, invalidArgument("to must be after from")
	case to.Sub(from) > maxStatsRange:
		return from, to, invalidArgument("the range must not exceed 400 days")
	}
	return from, to, nil
}

// statsZone loads the request's IANA zone; empty means UTC. "Local" is
// rejected: Go loads it as the server's zone, but it is not an IANA name
// and Postgres does not know it.
func statsZone(tz string) (string, *time.Location, error) {
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "Local" {
		return "", nil, invalidArgument("time_zone is not an IANA zone")
	}
	return tz, loc, nil
}

// GetRunStats counts the runs created in [from, to) per bucket and in total.
func (s *InsightsServer) GetRunStats(ctx context.Context, req *connect.Request[ajsv1.GetRunStatsRequest]) (*connect.Response[ajsv1.GetRunStatsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	from, to, err := statsRange(m.GetFrom(), m.GetTo())
	if err != nil {
		return nil, err
	}
	name, ok := statsBucketNames[m.GetBucket()]
	if !ok {
		return nil, invalidArgument("bucket is required")
	}
	tz, loc, err := statsZone(m.GetTimeZone())
	if err != nil {
		return nil, err
	}

	// Every bucket from the one holding from to the one holding the instant before to.
	var starts, keys []time.Time
	last := truncateWall(wallOf(to.Add(-time.Nanosecond).In(loc)), m.GetBucket())
	for w := truncateWall(wallOf(from.In(loc)), m.GetBucket()); !w.After(last); w = nextWall(w, m.GetBucket()) {
		st := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), 0, 0, 0, loc)
		if m.GetBucket() == ajsv1.StatsBucket_STATS_BUCKET_HOUR && !wallOf(st).Equal(w) {
			continue // the hour does not exist in the zone
		}
		if len(starts) == maxStatsBuckets {
			return nil, invalidArgument("the range holds more than %d buckets", maxStatsBuckets)
		}
		starts = append(starts, st)
		keys = append(keys, w)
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
		index[keys[i].UnixNano()] = i
	}
	for _, r := range rows {
		if r.IsTotal {
			resp.Total = runStatsFromRow(r, false)
			continue
		}
		i, ok := index[time.Date(r.BucketLocal.Time.Year(), r.BucketLocal.Time.Month(), r.BucketLocal.Time.Day(),
			r.BucketLocal.Time.Hour(), r.BucketLocal.Time.Minute(), 0, 0, time.UTC).UnixNano()]
		if !ok {
			return nil, s.internalError(ctx, "run stats bucket outside the range", fmt.Errorf("bucket %s", r.BucketLocal.Time.Format(time.RFC3339)))
		}
		resp.Buckets[i] = runStatsFromRow(r, true)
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
