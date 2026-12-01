package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func runStats(c clients, req *ajsv1.GetRunStatsRequest) (*ajsv1.GetRunStatsResponse, error) {
	resp, err := c.insights.GetRunStats(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// seedRunID inserts a run like seedRunRow and returns its ID.
func (h *harness) seedRunID(ns string, jobID, versionID uuid.UUID, status string, created, started, finished time.Time) uuid.UUID {
	h.t.Helper()
	var id uuid.UUID
	var st, fin *time.Time
	if !started.IsZero() {
		st = &started
	}
	if !finished.IsZero() {
		fin = &finished
	}
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id, created_at, started_at, finished_at)
		 VALUES ($1, $2, $3, $4, gen_random_uuid()::text, $5, $6, $7) RETURNING id`,
		h.namespaceUUID(ns), jobID, versionID, status, created, st, fin).Scan(&id); err != nil {
		h.t.Fatalf("insert run: %v", err)
	}
	return id
}

func (h *harness) seedTaskRun(ns string, runID uuid.UUID, taskID string, in, out int64, cost *int64, complete bool) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, status, input_tokens, output_tokens, cost_pusd, cost_complete)
		 VALUES ($1, $2, $3, 'succeeded', $4, $5, $6, $7)`,
		h.namespaceUUID(ns), runID, taskID, in, out, cost, complete); err != nil {
		h.t.Fatalf("insert task run: %v", err)
	}
}

func statsClient(h *harness) clients { return h.clients(h.token("team-a", auth.ScopeRead)) }

func TestRunStatsDayBucketsInZone(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	h.seedRunRow("team-a", job, v, "succeeded", mustTime(t, "2026-03-02T01:00:00Z"), time.Time{}, time.Time{}, time.Time{})

	resp, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		From: timestamppb.New(mustTime(t, "2026-02-28T03:00:00Z")), To: timestamppb.New(mustTime(t, "2026-03-03T03:00:00Z")),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY, TimeZone: "America/Sao_Paulo",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantStarts := []string{"2026-02-28T03:00:00Z", "2026-03-01T03:00:00Z", "2026-03-02T03:00:00Z"}
	wantCounts := []int32{0, 1, 0}
	if len(resp.Buckets) != 3 {
		t.Fatalf("buckets = %d, want 3", len(resp.Buckets))
	}
	for i, b := range resp.Buckets {
		if got := b.Start.AsTime(); !got.Equal(mustTime(t, wantStarts[i])) {
			t.Errorf("bucket %d start = %v, want %s", i, got, wantStarts[i])
		}
		if b.Succeeded != wantCounts[i] {
			t.Errorf("bucket %d succeeded = %d, want %d", i, b.Succeeded, wantCounts[i])
		}
	}
	if resp.Total.Start != nil || resp.Total.Succeeded != 1 {
		t.Errorf("total = %v", resp.Total)
	}
}

func TestRunStatsCountsAndPercentiles(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	base := mustTime(t, "2026-03-10T10:00:00Z")
	for i, secs := range []int{10, 20, 30, 40} {
		c := base.Add(time.Duration(i) * time.Minute)
		h.seedRunRow("team-a", job, v, "succeeded", c, c, c.Add(time.Duration(secs)*time.Second), time.Time{})
	}
	h.seedRunRow("team-a", job, v, "failed", base, base, base.Add(5*time.Minute), time.Time{})
	h.seedRunRow("team-a", job, v, "running", base, base, time.Time{}, base)

	resp, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		JobName: "alpha",
		From:    timestamppb.New(base.Add(-time.Hour)), To: timestamppb.New(base.Add(time.Hour)),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY,
	})
	if err != nil {
		t.Fatal(err)
	}
	tot := resp.Total
	if tot.Succeeded != 4 || tot.Failed != 1 || tot.Running != 1 || tot.Late != 1 {
		t.Errorf("total counts = %v", tot)
	}
	if got := tot.DurationP50.AsDuration(); got != 25*time.Second {
		t.Errorf("p50 = %v, want 25s", got)
	}
	if got := tot.DurationP95.AsDuration(); got != 38500*time.Millisecond {
		t.Errorf("p95 = %v, want 38.5s", got)
	}
	var sum int32
	for _, b := range resp.Buckets {
		sum += b.Succeeded + b.Failed + b.Running + b.Pending + b.Cancelling + b.Cancelled
	}
	if sum != 6 {
		t.Errorf("sum of buckets = %d, want 6", sum)
	}
	// A bucket with no succeeded run has no percentiles.
	empty, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		From: timestamppb.New(base.Add(-48 * time.Hour)), To: timestamppb.New(base.Add(-24 * time.Hour)),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY,
	})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Total.DurationP50 != nil || empty.Total.DurationP95 != nil {
		t.Errorf("empty total has percentiles: %v", empty.Total)
	}
}

func TestRunStatsCost(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	base := mustTime(t, "2026-03-10T10:00:00Z")
	five, seven := int64(5), int64(7)
	r1 := h.seedRunID("team-a", job, v, "succeeded", base, base, base.Add(time.Second))
	h.seedTaskRun("team-a", r1, "a", 100, 10, &five, true)
	h.seedTaskRun("team-a", r1, "b", 200, 20, &seven, true)
	req := &ajsv1.GetRunStatsRequest{
		From: timestamppb.New(base.Add(-time.Hour)), To: timestamppb.New(base.Add(time.Hour)),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_HOUR,
	}
	resp, err := runStats(statsClient(h), req)
	if err != nil {
		t.Fatal(err)
	}
	if tot := resp.Total; tot.CostPusd != 12 || tot.InputTokens != 300 || tot.OutputTokens != 30 || tot.CostIncomplete {
		t.Errorf("total = %v", tot)
	}

	r2 := h.seedRunID("team-a", job, v, "succeeded", base, base, base.Add(time.Second))
	h.seedTaskRun("team-a", r2, "a", 1, 1, nil, false)
	resp, err = runStats(statsClient(h), req)
	if err != nil {
		t.Fatal(err)
	}
	if tot := resp.Total; !tot.CostIncomplete || tot.CostPusd != 12 {
		t.Errorf("total = %v, want incomplete with cost 12", tot)
	}
	for _, b := range resp.Buckets {
		if b.Start.AsTime().Equal(base) && !b.CostIncomplete {
			t.Errorf("bucket at run time should be incomplete")
		}
	}
}

func TestRunStatsValidation(t *testing.T) {
	h := newHarness(t)
	c := statsClient(h)
	from := mustTime(t, "2026-01-01T00:00:00Z")
	tsOf := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(from.Add(d)) }
	day := 24 * time.Hour
	tests := []struct {
		name string
		req  *ajsv1.GetRunStatsRequest
		code connect.Code
	}{
		{"missing from", &ajsv1.GetRunStatsRequest{To: tsOf(day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}, connect.CodeInvalidArgument},
		{"missing to", &ajsv1.GetRunStatsRequest{From: tsOf(0), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}, connect.CodeInvalidArgument},
		{"to equals from", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(0), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}, connect.CodeInvalidArgument},
		{"to before from", &ajsv1.GetRunStatsRequest{From: tsOf(day), To: tsOf(0), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}, connect.CodeInvalidArgument},
		{"401 days", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(401 * day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_WEEK}, connect.CodeInvalidArgument},
		{"hour over 400 buckets", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(17 * day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_HOUR}, connect.CodeInvalidArgument},
		{"unknown zone", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY, TimeZone: "Mars/Base"}, connect.CodeInvalidArgument},
		// Go loads "Local", Postgres rejects it.
		{"Local zone", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY, TimeZone: "Local"}, connect.CodeInvalidArgument},
		{"unspecified bucket", &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(day)}, connect.CodeInvalidArgument},
		{"unknown job", &ajsv1.GetRunStatsRequest{JobName: "nope", From: tsOf(0), To: tsOf(day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}, connect.CodeNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runStats(c, tc.req)
			if got := connect.CodeOf(err); got != tc.code {
				t.Errorf("code = %v (%v), want %v", got, err, tc.code)
			}
		})
	}
	// 400 days of DAY buckets is the largest accepted range.
	if _, err := runStats(c, &ajsv1.GetRunStatsRequest{From: tsOf(0), To: tsOf(400 * day), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY}); err != nil {
		t.Errorf("400 days: %v", err)
	}
}

func TestRunStatsWeekAndMonthBuckets(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	// Wednesday 2026-03-11 falls in the ISO week starting Monday 2026-03-09.
	h.seedRunRow("team-a", job, v, "failed", mustTime(t, "2026-03-11T12:00:00Z"), time.Time{}, time.Time{}, time.Time{})
	for _, tc := range []struct {
		bucket ajsv1.StatsBucket
		start  string
		n      int
	}{
		{ajsv1.StatsBucket_STATS_BUCKET_WEEK, "2026-03-09T00:00:00Z", 2},
		{ajsv1.StatsBucket_STATS_BUCKET_MONTH, "2026-03-01T00:00:00Z", 2},
	} {
		resp, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
			From: timestamppb.New(mustTime(t, "2026-03-05T00:00:00Z")), To: timestamppb.New(mustTime(t, "2026-04-05T00:00:00Z")), Bucket: tc.bucket,
		})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, b := range resp.Buckets {
			if b.Failed == 1 {
				found = b.Start.AsTime().Equal(mustTime(t, tc.start))
			}
		}
		if !found {
			t.Errorf("%v: failed run not in bucket starting %s: %v", tc.bucket, tc.start, resp.Buckets)
		}
	}
}

func TestRunStatsNamespaceScoped(t *testing.T) {
	h := newHarness(t)
	base := mustTime(t, "2026-03-10T10:00:00Z")
	a, av := h.seedJobRow("team-a", "alpha")
	b, bv := h.seedJobRow("team-b", "alpha")
	h.seedRunRow("team-a", a, av, "succeeded", base, base, base.Add(time.Second), time.Time{})
	rb := h.seedRunID("team-b", b, bv, "succeeded", base, base, base.Add(time.Second))
	h.seedRunRow("team-b", b, bv, "failed", base, time.Time{}, time.Time{}, time.Time{})
	cost := int64(99)
	h.seedTaskRun("team-b", rb, "x", 5, 5, &cost, false)

	resp, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		JobName: "alpha",
		From:    timestamppb.New(base.Add(-time.Hour)), To: timestamppb.New(base.Add(time.Hour)), Bucket: ajsv1.StatsBucket_STATS_BUCKET_DAY,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tot := resp.Total; tot.Succeeded != 1 || tot.Failed != 0 || tot.CostPusd != 0 || tot.InputTokens != 0 || tot.CostIncomplete {
		t.Errorf("total leaks another namespace: %v", tot)
	}
}

func TestRunStatsDSTHourFallBack(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	// Both are 01:30 local in America/New_York on 2026-11-01 (the hour repeats).
	for _, s := range []string{"2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z"} {
		h.seedRunRow("team-a", job, v, "succeeded", mustTime(t, s), time.Time{}, time.Time{}, time.Time{})
	}
	resp, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		From: timestamppb.New(mustTime(t, "2026-11-01T04:00:00Z")), To: timestamppb.New(mustTime(t, "2026-11-01T08:00:00Z")),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_HOUR, TimeZone: "America/New_York",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 00:00, 01:00 (once), 02:00 local.
	if len(resp.Buckets) != 3 {
		t.Fatalf("buckets = %d, want 3", len(resp.Buckets))
	}
	var sum int32
	for _, b := range resp.Buckets {
		sum += b.Succeeded
	}
	if resp.Buckets[1].Succeeded != 2 || sum != resp.Total.Succeeded || sum != 2 {
		t.Errorf("buckets = %v, total = %v", resp.Buckets, resp.Total)
	}
}

func TestRunStatsDSTSpringForward(t *testing.T) {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "alpha")
	// 2026-03-08 local is 23 hours long in America/New_York.
	for _, s := range []string{"2026-03-08T05:30:00Z", "2026-03-09T03:59:00Z", "2026-03-09T04:00:00Z"} {
		h.seedRunRow("team-a", job, v, "failed", mustTime(t, s), time.Time{}, time.Time{}, time.Time{})
	}
	req := func(b ajsv1.StatsBucket) *ajsv1.GetRunStatsRequest {
		return &ajsv1.GetRunStatsRequest{
			From: timestamppb.New(mustTime(t, "2026-03-07T05:00:00Z")), To: timestamppb.New(mustTime(t, "2026-03-10T04:00:00Z")),
			Bucket: b, TimeZone: "America/New_York",
		}
	}
	resp, err := runStats(statsClient(h), req(ajsv1.StatsBucket_STATS_BUCKET_DAY))
	if err != nil {
		t.Fatal(err)
	}
	wantStarts := []string{"2026-03-07T05:00:00Z", "2026-03-08T05:00:00Z", "2026-03-09T04:00:00Z"}
	wantFailed := []int32{0, 2, 1}
	if len(resp.Buckets) != 3 {
		t.Fatalf("buckets = %d, want 3", len(resp.Buckets))
	}
	for i, b := range resp.Buckets {
		if !b.Start.AsTime().Equal(mustTime(t, wantStarts[i])) || b.Failed != wantFailed[i] {
			t.Errorf("bucket %d = %v, want start %s failed %d", i, b, wantStarts[i], wantFailed[i])
		}
	}
	// HOUR: the skipped 02:00 local has no bucket (23 hours that day).
	hr, err := runStats(statsClient(h), &ajsv1.GetRunStatsRequest{
		From: timestamppb.New(mustTime(t, "2026-03-08T05:00:00Z")), To: timestamppb.New(mustTime(t, "2026-03-09T04:00:00Z")),
		Bucket: ajsv1.StatsBucket_STATS_BUCKET_HOUR, TimeZone: "America/New_York",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hr.Buckets) != 23 {
		t.Errorf("hour buckets = %d, want 23", len(hr.Buckets))
	}
}
