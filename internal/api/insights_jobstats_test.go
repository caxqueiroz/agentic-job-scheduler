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

func jobStats(c clients, req *ajsv1.GetJobStatsRequest) (*ajsv1.GetJobStatsResponse, error) {
	resp, err := c.insights.GetJobStats(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// jobStatsFixture is a window [from, to) of one day whose previous period is
// [from-24h, from).
type jobStatsFixture struct {
	h        *harness
	c        clients
	from, to time.Time
	jobs     map[string][2]uuid.UUID
}

func newJobStatsFixture(t *testing.T, names ...string) *jobStatsFixture {
	h := newHarness(t)
	from := mustTime(t, "2026-03-10T00:00:00Z")
	f := &jobStatsFixture{h: h, c: h.clients(h.token("team-a", auth.ScopeRead)), from: from, to: from.Add(24 * time.Hour), jobs: map[string][2]uuid.UUID{}}
	for _, n := range names {
		j, v := h.seedJobRow("team-a", n)
		f.jobs[n] = [2]uuid.UUID{j, v}
	}
	return f
}

// run seeds a run of the job created at offset from the window start
// (negative is the previous period) that took dur; zero dur leaves it
// unstarted.
func (f *jobStatsFixture) run(job, status string, offset, dur time.Duration) uuid.UUID {
	created := f.from.Add(offset)
	var started, finished time.Time
	if dur > 0 {
		started, finished = created, created.Add(dur)
	}
	ids := f.jobs[job]
	return f.h.seedRunID("team-a", ids[0], ids[1], status, created, started, finished)
}

func (f *jobStatsFixture) get(t *testing.T) *ajsv1.GetJobStatsResponse {
	t.Helper()
	r, err := jobStats(f.c, &ajsv1.GetJobStatsRequest{From: timestamppb.New(f.from), To: timestamppb.New(f.to)})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func statsByJob(r *ajsv1.GetJobStatsResponse, name string) *ajsv1.JobStats {
	for _, s := range r.GetJobs() {
		if s.GetJobName() == name {
			return s
		}
	}
	return nil
}

func TestJobStatsCountsAndPercentiles(t *testing.T) {
	f := newJobStatsFixture(t, "beta", "alpha")
	for i, d := range []float64{10, 20, 30, 40} {
		f.run("alpha", "succeeded", time.Duration(i+1)*time.Hour, sec(d))
	}
	f.run("alpha", "failed", 5*time.Hour, sec(99))
	f.run("alpha", "pending", 6*time.Hour, 0)
	f.run("beta", "failed", time.Hour, sec(1))
	f.run("beta", "succeeded", 2*time.Hour, sec(7))
	// Outside the window and its previous period.
	f.run("alpha", "succeeded", 30*time.Hour, sec(1000))

	r := f.get(t)
	if len(r.GetJobs()) != 2 || r.GetJobs()[0].GetJobName() != "alpha" || r.GetJobs()[1].GetJobName() != "beta" {
		t.Fatalf("jobs = %v, want alpha then beta", r.GetJobs())
	}
	a, b := r.GetJobs()[0], r.GetJobs()[1]
	if a.GetRuns() != 6 || a.GetFailed() != 1 {
		t.Errorf("alpha runs/failed = %d/%d, want 6/1", a.GetRuns(), a.GetFailed())
	}
	if got := a.GetDurationP50().AsDuration(); got != sec(25) {
		t.Errorf("alpha p50 = %v, want 25s", got)
	}
	if got := a.GetDurationP95().AsDuration(); got != sec(38.5) {
		t.Errorf("alpha p95 = %v, want 38.5s", got)
	}
	if b.GetRuns() != 2 || b.GetFailed() != 1 || b.GetDurationP50().AsDuration() != sec(7) || b.GetDurationP95().AsDuration() != sec(7) {
		t.Errorf("beta = %v, want 2 runs, 1 failed, p50 = p95 = 7s", b)
	}
	if a.GetPreviousP50() != nil || b.GetPreviousP50() != nil {
		t.Errorf("previous_p50 = %v / %v, want unset", a.GetPreviousP50(), b.GetPreviousP50())
	}
}

func TestJobStatsNoDurations(t *testing.T) {
	f := newJobStatsFixture(t, "alpha")
	f.run("alpha", "failed", time.Hour, sec(3))
	r := f.get(t)
	if len(r.GetJobs()) != 1 {
		t.Fatalf("jobs = %v, want one", r.GetJobs())
	}
	if a := r.GetJobs()[0]; a.GetDurationP50() != nil || a.GetDurationP95() != nil {
		t.Errorf("alpha = %v, want no durations without a succeeded run", a)
	}
}

func TestJobStatsPreviousPeriod(t *testing.T) {
	tests := []struct {
		name          string
		current, prev int
		want          time.Duration // zero: unset
	}{
		{"five in each", 5, 5, sec(10)},
		{"four before", 5, 4, 0},
		{"four now", 4, 5, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newJobStatsFixture(t, "alpha")
			for i := range tc.current {
				f.run("alpha", "succeeded", time.Duration(i+1)*time.Hour, sec(20))
			}
			for i := range tc.prev {
				f.run("alpha", "succeeded", -time.Duration(i+1)*time.Hour, sec(10))
			}
			// Failed runs do not count toward the threshold.
			f.run("alpha", "failed", 7*time.Hour, sec(1))
			f.run("alpha", "failed", -7*time.Hour, sec(1))

			a := statsByJob(f.get(t), "alpha")
			if a == nil {
				t.Fatal("alpha missing")
			}
			if a.GetRuns() != int32(tc.current+1) {
				t.Errorf("runs = %d, want %d (the previous period is not counted)", a.GetRuns(), tc.current+1)
			}
			switch {
			case tc.want == 0 && a.GetPreviousP50() != nil:
				t.Errorf("previous_p50 = %v, want unset", a.GetPreviousP50().AsDuration())
			case tc.want != 0 && a.GetPreviousP50().AsDuration() != tc.want:
				t.Errorf("previous_p50 = %v, want %v", a.GetPreviousP50().AsDuration(), tc.want)
			}
		})
	}
}

// A job that ran only in the previous period is not listed.
func TestJobStatsPreviousOnly(t *testing.T) {
	f := newJobStatsFixture(t, "alpha", "beta")
	f.run("alpha", "succeeded", time.Hour, sec(1))
	f.run("beta", "succeeded", -time.Hour, sec(1))
	r := f.get(t)
	if len(r.GetJobs()) != 1 || r.GetJobs()[0].GetJobName() != "alpha" {
		t.Errorf("jobs = %v, want only alpha", r.GetJobs())
	}
}

func TestJobStatsCost(t *testing.T) {
	f := newJobStatsFixture(t, "alpha", "beta")
	c5, c7, c100 := int64(5), int64(7), int64(100)
	a1 := f.run("alpha", "succeeded", time.Hour, sec(1))
	f.h.seedTaskRun("team-a", a1, "x", 10, 1, &c5, true)
	f.h.seedTaskRun("team-a", a1, "y", 20, 2, &c7, true)
	a2 := f.run("alpha", "failed", 2*time.Hour, sec(1))
	f.h.seedTaskRun("team-a", a2, "x", 1, 1, &c5, true)
	b1 := f.run("beta", "succeeded", time.Hour, sec(1))
	f.h.seedTaskRun("team-a", b1, "x", 3, 4, nil, false)
	// The previous period's usage is not counted.
	p := f.run("alpha", "succeeded", -time.Hour, sec(1))
	f.h.seedTaskRun("team-a", p, "x", 1000, 1000, &c100, false)

	r := f.get(t)
	a, b := statsByJob(r, "alpha"), statsByJob(r, "beta")
	if a.GetCostPusd() != 17 || a.GetInputTokens() != 31 || a.GetOutputTokens() != 4 || a.GetCostIncomplete() {
		t.Errorf("alpha = %v, want cost 17, tokens 31/4, complete", a)
	}
	if !b.GetCostIncomplete() || b.GetCostPusd() != 0 || b.GetInputTokens() != 3 || b.GetOutputTokens() != 4 {
		t.Errorf("beta = %v, want incomplete, cost 0, tokens 3/4", b)
	}
}

func TestJobStatsNamespaceScoped(t *testing.T) {
	f := newJobStatsFixture(t, "alpha")
	f.run("alpha", "succeeded", time.Hour, sec(1))
	jb, vb := f.h.seedJobRow("team-b", "alpha")
	f.h.seedRunID("team-b", jb, vb, "failed", f.from.Add(time.Hour), time.Time{}, time.Time{})
	f.h.seedJobRow("team-b", "gamma")

	r := f.get(t)
	if len(r.GetJobs()) != 1 || r.GetJobs()[0].GetRuns() != 1 || r.GetJobs()[0].GetFailed() != 0 {
		t.Errorf("team-a = %v, want alpha with its one succeeded run", r.GetJobs())
	}
	other := f.h.clients(f.h.token("team-b", auth.ScopeRead))
	rb, err := jobStats(other, &ajsv1.GetJobStatsRequest{From: timestamppb.New(f.from), To: timestamppb.New(f.to)})
	if err != nil || len(rb.GetJobs()) != 1 || rb.GetJobs()[0].GetRuns() != 1 || rb.GetJobs()[0].GetFailed() != 1 {
		t.Errorf("team-b = %v, %v, want alpha with its one failed run", rb, err)
	}
}

func TestJobStatsEmpty(t *testing.T) {
	f := newJobStatsFixture(t, "alpha")
	r := f.get(t)
	if len(r.GetJobs()) != 0 {
		t.Errorf("jobs = %v, want none", r.GetJobs())
	}
}

func TestJobStatsValidation(t *testing.T) {
	f := newJobStatsFixture(t, "alpha")
	day := 24 * time.Hour
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(f.from.Add(d)) }
	tests := []struct {
		name string
		req  *ajsv1.GetJobStatsRequest
		code connect.Code
	}{
		{"missing from", &ajsv1.GetJobStatsRequest{To: at(day)}, connect.CodeInvalidArgument},
		{"missing to", &ajsv1.GetJobStatsRequest{From: at(0)}, connect.CodeInvalidArgument},
		{"to equals from", &ajsv1.GetJobStatsRequest{From: at(0), To: at(0)}, connect.CodeInvalidArgument},
		{"401 days", &ajsv1.GetJobStatsRequest{From: at(0), To: at(401 * day)}, connect.CodeInvalidArgument},
		{"400 days", &ajsv1.GetJobStatsRequest{From: at(0), To: at(400 * day)}, 0},
		{"bad zone", &ajsv1.GetJobStatsRequest{From: at(0), To: at(day), TimeZone: "Mars/Olympus"}, connect.CodeInvalidArgument},
		// Go loads "Local", Postgres rejects it.
		{"Local zone", &ajsv1.GetJobStatsRequest{From: at(0), To: at(day), TimeZone: "Local"}, connect.CodeInvalidArgument},
		{"good zone", &ajsv1.GetJobStatsRequest{From: at(0), To: at(day), TimeZone: "Europe/Paris"}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := jobStats(f.c, tc.req)
			if got := connect.CodeOf(err); err != nil && got != tc.code || err == nil && tc.code != 0 {
				t.Errorf("code = %v (%v), want %v", got, err, tc.code)
			}
		})
	}
}
