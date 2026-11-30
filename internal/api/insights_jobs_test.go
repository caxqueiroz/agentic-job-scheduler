package api_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// seedJobRow inserts a job with one version and returns their IDs.
func (h *harness) seedJobRow(ns, name string) (jobID, versionID uuid.UUID) {
	h.t.Helper()
	ctx := context.Background()
	nsID := h.namespaceUUID(ns)
	if err := h.pool.QueryRow(ctx,
		"INSERT INTO jobs (namespace_id, name, latest_version) VALUES ($1, $2, 1) RETURNING id", nsID, name).Scan(&jobID); err != nil {
		h.t.Fatalf("insert job: %v", err)
	}
	if err := h.pool.QueryRow(ctx,
		"INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest) VALUES ($1, $2, 1, '{}', 'ref', decode(repeat('00', 32), 'hex')) RETURNING id",
		nsID, jobID).Scan(&versionID); err != nil {
		h.t.Fatalf("insert version: %v", err)
	}
	return jobID, versionID
}

// seedRunRow inserts a run; zero started, finished and late stay NULL.
func (h *harness) seedRunRow(ns string, jobID, versionID uuid.UUID, status string, created, started, finished, late time.Time) {
	h.t.Helper()
	nz := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id, created_at, started_at, finished_at, late_at)
		 VALUES ($1, $2, $3, $4, gen_random_uuid()::text, $5, $6, $7, $8)`,
		h.namespaceUUID(ns), jobID, versionID, status, created, nz(started), nz(finished), nz(late)); err != nil {
		h.t.Fatalf("insert run: %v", err)
	}
}

func (h *harness) seedSchedule(ns string, jobID, versionID uuid.UUID, cron string) {
	h.t.Helper()
	if _, err := h.q.PutScheduleWanted(context.Background(), db.PutScheduleWantedParams{
		NamespaceID: h.namespaceUUID(ns), JobID: jobID, JobVersionID: versionID,
		TemporalScheduleID: "sched-" + jobID.String(), Cron: cron, Timezone: "UTC", Overlap: "skip",
	}); err != nil {
		h.t.Fatalf("put schedule: %v", err)
	}
}

// seedSummaries builds the data of the brief; it returns a read client for team-a.
func seedSummaries(t *testing.T) (*harness, clients, uuid.UUID) {
	t.Helper()
	h := newHarness(t)
	now := time.Now().UTC()

	alpha, av := h.seedJobRow("team-a", "alpha")
	h.seedRunRow("team-a", alpha, av, "running", now, now.Add(-2*time.Minute), time.Time{}, time.Time{})
	statuses := []string{"succeeded", "succeeded", "failed"}
	for i := 1; i < 30; i++ {
		created := now.Add(-time.Duration(i) * time.Hour)
		var late time.Time
		if i == 3 {
			late = created
		}
		h.seedRunRow("team-a", alpha, av, statuses[(i-1)%3], created, created, created.Add(time.Minute), late)
	}
	old := now.Add(-35 * 24 * time.Hour)
	h.seedRunRow("team-a", alpha, av, "succeeded", old, old, old.Add(time.Minute), time.Time{})
	h.seedRunRow("team-a", alpha, av, "cancelled", old.Add(-time.Hour), old, old.Add(time.Minute), time.Time{})

	beta, bv := h.seedJobRow("team-a", "beta")
	h.seedRunRow("team-a", beta, bv, "cancelled", now.Add(-time.Hour), now.Add(-time.Hour), now.Add(-59*time.Minute), time.Time{})
	h.seedSchedule("team-a", beta, bv, "0 9 * * *")

	h.seedJobRow("team-a", "gamma_x")

	other, ov := h.seedJobRow("team-b", "alpha")
	h.seedRunRow("team-b", other, ov, "failed", now, now, now, time.Time{})

	return h, h.clients(h.token("team-a", auth.ScopeRead)), beta
}

func summaries(t *testing.T, c clients, req *ajsv1.ListJobSummariesRequest) *ajsv1.ListJobSummariesResponse {
	t.Helper()
	resp, err := c.insights.ListJobSummaries(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("ListJobSummaries: %v", err)
	}
	return resp.Msg
}

func jobNames(r *ajsv1.ListJobSummariesResponse) []string {
	var out []string
	for _, j := range r.GetJobs() {
		out = append(out, j.GetName())
	}
	return out
}

func byName(t *testing.T, r *ajsv1.ListJobSummariesResponse, name string) *ajsv1.JobSummary {
	t.Helper()
	for _, j := range r.GetJobs() {
		if j.GetName() == name {
			return j
		}
	}
	t.Fatalf("job %q missing from %v", name, jobNames(r))
	return nil
}

func TestJobSummariesDefaults(t *testing.T) {
	_, c, _ := seedSummaries(t)
	r := summaries(t, c, &ajsv1.ListJobSummariesRequest{})

	if got, want := jobNames(r), []string{"alpha", "beta", "gamma_x"}; !slices.Equal(got, want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}
	a := byName(t, r, "alpha")
	if a.GetLatestVersion() != 1 {
		t.Errorf("latest_version = %d", a.GetLatestVersion())
	}
	if n := len(a.GetRecentRuns()); n != 25 {
		t.Fatalf("alpha recent_runs = %d, want 25", n)
	}
	runs := a.GetRecentRuns()
	if runs[0].GetStatus() != ajsv1.RunStatus_RUN_STATUS_RUNNING {
		t.Errorf("newest status = %v", runs[0].GetStatus())
	}
	if d := runs[0].GetDuration().AsDuration(); d < 115*time.Second || d > 125*time.Second {
		t.Errorf("running duration = %v, want about 2m", d)
	}
	if d := runs[1].GetDuration().AsDuration(); d != time.Minute {
		t.Errorf("finished duration = %v, want 1m", d)
	}
	for i := 1; i < len(runs); i++ {
		if !runs[i].GetCreatedAt().AsTime().Before(runs[i-1].GetCreatedAt().AsTime()) {
			t.Fatalf("recent_runs not newest first at %d", i)
		}
	}
	if a.GetSucceeded() != 20 || a.GetFailed() != 9 || a.GetCancelled() != 0 {
		t.Errorf("counts = %d/%d/%d, want 20/9/0 (older runs excluded)", a.GetSucceeded(), a.GetFailed(), a.GetCancelled())
	}
	if a.GetSchedule() != nil || a.GetNextRunAt() != nil {
		t.Errorf("alpha has no schedule: %v %v", a.GetSchedule(), a.GetNextRunAt())
	}

	b := byName(t, r, "beta")
	if b.GetSchedule() == nil || b.GetSchedule().GetCron() != "0 9 * * *" || b.GetSchedule().GetDescription() == "" {
		t.Fatalf("beta schedule = %v", b.GetSchedule())
	}
	if len(b.GetSchedule().GetNextRunTimes()) != 0 {
		t.Errorf("schedule next_run_times should stay empty")
	}
	next := time.Now().UTC().Truncate(24 * time.Hour).Add(9 * time.Hour)
	if !next.After(time.Now()) {
		next = next.Add(24 * time.Hour)
	}
	if got := b.GetNextRunAt().AsTime(); !got.Equal(next) {
		t.Errorf("beta next_run_at = %v, want %v", got, next)
	}
	if b.GetCancelled() != 1 {
		t.Errorf("beta cancelled = %d", b.GetCancelled())
	}

	g := byName(t, r, "gamma_x")
	if len(g.GetRecentRuns()) != 0 || g.GetSchedule() != nil || g.GetNextRunAt() != nil {
		t.Errorf("gamma = %v", g)
	}
}

func TestJobSummariesFilters(t *testing.T) {
	_, c, _ := seedSummaries(t)
	yes, no := true, false
	tests := []struct {
		name string
		req  *ajsv1.ListJobSummariesRequest
		want []string
	}{
		// Job names cannot hold %, so "%" matches nothing; unescaped it would match all.
		{"literal underscore", &ajsv1.ListJobSummariesRequest{NameContains: "_"}, []string{"gamma_x"}},
		{"literal percent", &ajsv1.ListJobSummariesRequest{NameContains: "%"}, nil},
		{"literal backslash", &ajsv1.ListJobSummariesRequest{NameContains: `\`}, nil},
		{"case-insensitive", &ajsv1.ListJobSummariesRequest{NameContains: "ALP"}, []string{"alpha"}},
		{"latest running", &ajsv1.ListJobSummariesRequest{LatestStatuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_RUNNING}}, []string{"alpha"}},
		{"latest cancelled", &ajsv1.ListJobSummariesRequest{LatestStatuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_CANCELLED}}, []string{"beta"}},
		{"scheduled", &ajsv1.ListJobSummariesRequest{HasSchedule: &yes}, []string{"beta"}},
		{"unscheduled", &ajsv1.ListJobSummariesRequest{HasSchedule: &no}, []string{"alpha", "gamma_x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jobNames(summaries(t, c, tt.req)); !slices.Equal(got, tt.want) {
				t.Errorf("jobs = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestJobSummariesLimits(t *testing.T) {
	_, c, _ := seedSummaries(t)
	ctx := context.Background()

	_, err := c.insights.ListJobSummaries(ctx, connect.NewRequest(&ajsv1.ListJobSummariesRequest{RecentRuns: 101}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("recent_runs 101: %v", err)
	}
	r := summaries(t, c, &ajsv1.ListJobSummariesRequest{RecentRuns: 3})
	if n := len(byName(t, r, "alpha").GetRecentRuns()); n != 3 {
		t.Errorf("recent_runs 3 gave %d", n)
	}

	p1 := summaries(t, c, &ajsv1.ListJobSummariesRequest{PageSize: 2})
	if got := jobNames(p1); !slices.Equal(got, []string{"alpha", "beta"}) || p1.GetNextPageToken() == "" {
		t.Fatalf("page 1 = %v token %q", got, p1.GetNextPageToken())
	}
	p2 := summaries(t, c, &ajsv1.ListJobSummariesRequest{PageSize: 2, PageToken: p1.GetNextPageToken()})
	if got := jobNames(p2); !slices.Equal(got, []string{"gamma_x"}) || p2.GetNextPageToken() != "" {
		t.Errorf("page 2 = %v token %q", got, p2.GetNextPageToken())
	}
}

func TestJobSummariesPausedHasNoNextRun(t *testing.T) {
	h, c, beta := seedSummaries(t)
	if _, err := h.q.SetSchedulePaused(context.Background(), db.SetSchedulePausedParams{
		NamespaceID: h.namespaceUUID("team-a"), JobID: beta, Paused: true, PauseNote: "x",
	}); err != nil {
		t.Fatal(err)
	}
	b := byName(t, summaries(t, c, &ajsv1.ListJobSummariesRequest{}), "beta")
	if !b.GetSchedule().GetPaused() || b.GetNextRunAt() != nil {
		t.Errorf("paused = %v, next_run_at = %v", b.GetSchedule().GetPaused(), b.GetNextRunAt())
	}
}

func TestJobSummariesLateFlag(t *testing.T) {
	_, c, _ := seedSummaries(t)
	a := byName(t, summaries(t, c, &ajsv1.ListJobSummariesRequest{}), "alpha")
	var late []int
	for i, r := range a.GetRecentRuns() {
		if r.GetLate() {
			late = append(late, i)
		}
	}
	if !slices.Equal(late, []int{3}) {
		t.Errorf("late runs at %v, want [3]", late)
	}
}

func TestJobSummariesBusinessDayCalendar(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 1)))
	mustDeploy(t, a, "ledger", scheduledSpec(t, businessDay("br", 2)))

	r := summaries(t, a, &ajsv1.ListJobSummariesRequest{})
	for _, name := range []string{"ledger", "reports"} {
		j := byName(t, r, name)
		s := j.GetSchedule()
		if s.GetCalendar() != "br" || s.GetBusinessDay() == nil || s.GetNextRunTimesUnavailable() {
			t.Fatalf("%s schedule = %v", name, s)
		}
		next := j.GetNextRunAt().AsTime()
		if !next.After(time.Now()) || next.After(time.Now().AddDate(0, 0, 45)) {
			t.Errorf("%s next_run_at = %v", name, next)
		}
	}
	// The summary and GetSchedule agree on the next run.
	want := getSchedule(t, a, "reports").GetNextRunTimes()[0].AsTime()
	if got := byName(t, r, "reports").GetNextRunAt().AsTime(); !got.Equal(want) {
		t.Errorf("summary next %v, GetSchedule next %v", got, want)
	}
}
