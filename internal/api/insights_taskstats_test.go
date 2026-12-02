package api_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func taskStats(c clients, req *ajsv1.GetTaskStatsRequest) (*ajsv1.GetTaskStatsResponse, error) {
	resp, err := c.insights.GetTaskStats(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// statsAttempt describes one task_runs row for seedStatsAttempt.
type statsAttempt struct {
	task     string
	attempt  int
	status   string
	dur      time.Duration // finished = started + dur; zero means no finish time
	in, out  int64
	cost     *int64
	complete bool
}

func (h *harness) seedStatsAttempt(ns string, runID uuid.UUID, started time.Time, a statsAttempt) {
	h.t.Helper()
	var fin *time.Time
	if a.dur > 0 {
		f := started.Add(a.dur)
		fin = &f
	}
	if a.attempt == 0 {
		a.attempt = 1
	}
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, started_at, finished_at, input_tokens, output_tokens, cost_pusd, cost_complete)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		h.namespaceUUID(ns), runID, a.task, a.attempt, a.status, started, fin, a.in, a.out, a.cost, a.complete); err != nil {
		h.t.Fatalf("insert task run: %v", err)
	}
}

// statsFixture is a job and a window [from, to) whose previous period is
// [from-24h, from).
type statsFixture struct {
	h        *harness
	c        clients
	job, ver uuid.UUID
	from, to time.Time
}

func newStatsFixture(t *testing.T) *statsFixture {
	h := newHarness(t)
	job, v := h.seedJobRow("team-a", "etl")
	from := mustTime(t, "2026-03-10T00:00:00Z")
	return &statsFixture{h: h, c: h.clients(h.token("team-a", auth.ScopeRead)), job: job, ver: v, from: from, to: from.Add(24 * time.Hour)}
}

// run seeds a run created at offset from the window start (negative is the
// previous period) with the attempts, all started at the run's creation.
func (f *statsFixture) run(offset time.Duration, attempts ...statsAttempt) uuid.UUID {
	created := f.from.Add(offset)
	id := f.h.seedGridRun("team-a", f.job, f.ver, created)
	for _, a := range attempts {
		f.h.seedStatsAttempt("team-a", id, created, a)
	}
	return id
}

func (f *statsFixture) get(t *testing.T) *ajsv1.GetTaskStatsResponse {
	t.Helper()
	r, err := taskStats(f.c, &ajsv1.GetTaskStatsRequest{JobName: "etl", From: timestamppb.New(f.from), To: timestamppb.New(f.to)})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func statsByTask(r *ajsv1.GetTaskStatsResponse, task string) *ajsv1.TaskStats {
	for _, s := range r.GetTasks() {
		if s.GetTaskId() == task {
			return s
		}
	}
	return nil
}

func sec(n float64) time.Duration { return time.Duration(n * float64(time.Second)) }

func TestTaskStatsDurationsAndFailures(t *testing.T) {
	f := newStatsFixture(t)
	for i, d := range []float64{10, 20, 30, 40} {
		f.run(time.Duration(i+1)*time.Hour, statsAttempt{task: "a", status: "succeeded", dur: sec(d), complete: true})
	}
	f.run(5*time.Hour, statsAttempt{task: "a", status: "failed", dur: sec(99), complete: true})
	f.run(6*time.Hour, statsAttempt{task: "b", status: "failed", dur: sec(1), complete: true})

	r := f.get(t)
	if len(r.GetTasks()) != 2 || r.GetTasks()[0].GetTaskId() != "a" || r.GetTasks()[1].GetTaskId() != "b" {
		t.Fatalf("tasks = %v, want a then b", r.GetTasks())
	}
	a, b := r.GetTasks()[0], r.GetTasks()[1]
	if a.GetRuns() != 5 || a.GetFailed() != 1 {
		t.Errorf("a runs/failed = %d/%d, want 5/1", a.GetRuns(), a.GetFailed())
	}
	if got := a.GetDurationP50().AsDuration(); got != sec(25) {
		t.Errorf("a p50 = %v, want 25s", got)
	}
	if got := a.GetDurationP95().AsDuration(); got != sec(38.5) {
		t.Errorf("a p95 = %v, want 38.5s", got)
	}
	if a.GetPreviousP50() != nil {
		t.Errorf("a previous_p50 = %v, want unset", a.GetPreviousP50())
	}
	if b.GetRuns() != 1 || b.GetFailed() != 1 || b.GetDurationP50() != nil || b.GetDurationP95() != nil {
		t.Errorf("b = %v, want 1 run, 1 failed, no durations", b)
	}
}

func TestTaskStatsPreviousPeriod(t *testing.T) {
	f := newStatsFixture(t)
	for i := range 5 {
		f.run(time.Duration(i+1)*time.Hour, statsAttempt{task: "a", status: "succeeded", dur: sec(20), complete: true})
		f.run(-time.Duration(i+1)*time.Hour, statsAttempt{task: "a", status: "succeeded", dur: sec(10), complete: true})
	}
	// c: 5 runs now, only 4 before.
	for i := range 5 {
		f.run(time.Duration(i+1)*time.Hour, statsAttempt{task: "c", status: "succeeded", dur: sec(20), complete: true})
	}
	for i := range 4 {
		f.run(-time.Duration(i+1)*time.Hour, statsAttempt{task: "c", status: "succeeded", dur: sec(10), complete: true})
	}
	// d: 4 runs now, 5 before.
	for i := range 4 {
		f.run(time.Duration(i+1)*time.Hour, statsAttempt{task: "d", status: "succeeded", dur: sec(20), complete: true})
	}
	for i := range 5 {
		f.run(-time.Duration(i+1)*time.Hour, statsAttempt{task: "d", status: "succeeded", dur: sec(10), complete: true})
	}

	r := f.get(t)
	if got := statsByTask(r, "a").GetPreviousP50().AsDuration(); got != sec(10) {
		t.Errorf("a previous_p50 = %v, want 10s", got)
	}
	if got := statsByTask(r, "a").GetRuns(); got != 5 {
		t.Errorf("a runs = %d, want 5 (the previous period is not counted)", got)
	}
	if p := statsByTask(r, "c").GetPreviousP50(); p != nil {
		t.Errorf("c previous_p50 = %v, want unset with 4 previous runs", p)
	}
	if p := statsByTask(r, "d").GetPreviousP50(); p != nil {
		t.Errorf("d previous_p50 = %v, want unset with 4 current runs", p)
	}
}

func TestTaskStatsCost(t *testing.T) {
	f := newStatsFixture(t)
	c5, c7 := int64(5), int64(7)
	// Two attempts of one task: the failed one counts as well.
	f.run(time.Hour,
		statsAttempt{task: "a", attempt: 1, status: "failed", dur: sec(1), in: 10, out: 1, cost: &c5, complete: true},
		statsAttempt{task: "a", attempt: 2, status: "succeeded", dur: sec(2), in: 20, out: 2, cost: &c7, complete: true})
	// A task with an unpriced attempt.
	f.run(2*time.Hour, statsAttempt{task: "b", status: "succeeded", dur: sec(1), in: 3, out: 4, cost: nil, complete: false})

	r := f.get(t)
	a, b := statsByTask(r, "a"), statsByTask(r, "b")
	if a.GetCostPusd() != 12 || a.GetInputTokens() != 30 || a.GetOutputTokens() != 3 || a.GetCostIncomplete() {
		t.Errorf("a = %v, want cost 12, tokens 30/3, complete", a)
	}
	if a.GetRuns() != 1 || a.GetFailed() != 0 || a.GetDurationP50().AsDuration() != sec(2) {
		t.Errorf("a runs/failed/p50 = %d/%d/%v, want 1/0/2s (the final attempt)", a.GetRuns(), a.GetFailed(), a.GetDurationP50().AsDuration())
	}
	if !b.GetCostIncomplete() || b.GetInputTokens() != 3 || b.GetOutputTokens() != 4 {
		t.Errorf("b = %v, want incomplete with tokens 3/4", b)
	}
}

func TestTaskStatsFanOut(t *testing.T) {
	f := newStatsFixture(t)
	c1 := int64(1)
	created := f.from.Add(time.Hour)
	run := f.h.seedGridRun("team-a", f.job, f.ver, created)
	// Instances start at +0, +2 s and +4 s, taking 5 s: first start to last finish is 9 s.
	for i := range 3 {
		f.h.seedStatsAttempt("team-a", run, created.Add(sec(float64(2*i))),
			statsAttempt{task: fmt.Sprintf("m[%d]", i), status: "succeeded", dur: sec(5), in: 1, out: 1, cost: &c1, complete: true})
	}
	// A run where one instance failed.
	f.run(2*time.Hour,
		statsAttempt{task: "m[0]", status: "succeeded", dur: sec(1), complete: true},
		statsAttempt{task: "m[1]", status: "failed", dur: sec(1), complete: true})

	r := f.get(t)
	if len(r.GetTasks()) != 1 {
		t.Fatalf("tasks = %v, want one row for m", r.GetTasks())
	}
	m := r.GetTasks()[0]
	if m.GetTaskId() != "m" || m.GetRuns() != 2 || m.GetFailed() != 1 {
		t.Errorf("m = %v, want id m, 2 runs, 1 failed", m)
	}
	if got := m.GetDurationP50().AsDuration(); got != sec(9) {
		t.Errorf("m p50 = %v, want 9s (only the succeeded roll-up counts)", got)
	}
	if m.GetInputTokens() != 3 || m.GetCostPusd() != 3 {
		t.Errorf("m tokens/cost = %d/%d, want 3/3 summed over instances", m.GetInputTokens(), m.GetCostPusd())
	}
}

// A task whose instances were all skipped did not run.
func TestTaskStatsSkippedIsNotARun(t *testing.T) {
	f := newStatsFixture(t)
	f.run(time.Hour, statsAttempt{task: "s", status: "skipped", complete: true})
	r := f.get(t)
	if s := statsByTask(r, "s"); s != nil && s.GetRuns() != 0 {
		t.Errorf("s = %v, want no runs", s)
	}
}

// The SQL roll-up must agree with rollUp on every mix of instance statuses.
func TestTaskStatsRollUpAgreesWithGo(t *testing.T) {
	statuses := []string{"pending", "running", "waiting", "succeeded", "failed", "cancelled", "skipped"}
	var combos [][]string
	for _, a := range statuses {
		for _, b := range statuses {
			combos = append(combos, []string{a, b})
			for _, c := range statuses {
				combos = append(combos, []string{a, b, c})
			}
		}
	}
	f := newStatsFixture(t)
	for i, combo := range combos {
		created := f.from.Add(time.Duration(i+1) * time.Second)
		task := fmt.Sprintf("t%d", i)
		run := f.h.seedGridRun("team-a", f.job, f.ver, created)
		for j, st := range combo {
			// An earlier failed attempt must not matter once a later one replaced it.
			f.h.seedStatsAttempt("team-a", run, created, statsAttempt{task: fmt.Sprintf("%s[%d]", task, j), attempt: 1, status: "failed", dur: sec(1), complete: true})
			f.h.seedStatsAttempt("team-a", run, created, statsAttempt{task: fmt.Sprintf("%s[%d]", task, j), attempt: 2, status: st, dur: sec(3), complete: true})
		}
	}
	r := f.get(t)
	for i, combo := range combos {
		s := statsByTask(r, fmt.Sprintf("t%d", i))
		goStatus := api.RollUp(combo)
		switch goStatus {
		case "skipped":
			if s != nil && s.GetRuns() != 0 {
				t.Errorf("%v: Go says skipped, SQL counts %d runs", combo, s.GetRuns())
			}
			continue
		}
		if s == nil || s.GetRuns() != 1 {
			t.Errorf("%v: Go says %s, SQL has %v", combo, goStatus, s)
			continue
		}
		if failed := s.GetFailed() == 1; failed != (goStatus == "failed") {
			t.Errorf("%v: Go says %s, SQL failed = %v", combo, goStatus, failed)
		}
		if succeeded := s.GetDurationP50() != nil; succeeded != (goStatus == "succeeded") {
			t.Errorf("%v: Go says %s, SQL succeeded = %v", combo, goStatus, succeeded)
		}
	}
}

func TestTaskStatsValidation(t *testing.T) {
	f := newStatsFixture(t)
	f.run(time.Hour, statsAttempt{task: "a", status: "succeeded", dur: sec(1), complete: true})
	day := 24 * time.Hour
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(f.from.Add(d)) }
	tests := []struct {
		name string
		req  *ajsv1.GetTaskStatsRequest
		code connect.Code
	}{
		{"missing from", &ajsv1.GetTaskStatsRequest{JobName: "etl", To: at(day)}, connect.CodeInvalidArgument},
		{"missing to", &ajsv1.GetTaskStatsRequest{JobName: "etl", From: at(0)}, connect.CodeInvalidArgument},
		{"to equals from", &ajsv1.GetTaskStatsRequest{JobName: "etl", From: at(0), To: at(0)}, connect.CodeInvalidArgument},
		{"401 days", &ajsv1.GetTaskStatsRequest{JobName: "etl", From: at(0), To: at(401 * day)}, connect.CodeInvalidArgument},
		{"400 days", &ajsv1.GetTaskStatsRequest{JobName: "etl", From: at(0), To: at(400 * day)}, 0},
		{"unknown job", &ajsv1.GetTaskStatsRequest{JobName: "nope", From: at(0), To: at(day)}, connect.CodeNotFound},
		{"no job name", &ajsv1.GetTaskStatsRequest{From: at(0), To: at(day)}, connect.CodeInvalidArgument},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := taskStats(f.c, tc.req)
			if got := connect.CodeOf(err); err != nil && got != tc.code || err == nil && tc.code != 0 {
				t.Errorf("code = %v (%v), want %v", got, err, tc.code)
			}
		})
	}
}

func TestTaskStatsNamespaceScoped(t *testing.T) {
	f := newStatsFixture(t)
	f.run(time.Hour, statsAttempt{task: "a", status: "succeeded", dur: sec(1), complete: true})
	other := f.h.clients(f.h.token("team-b", auth.ScopeRead))
	_, err := taskStats(other, &ajsv1.GetTaskStatsRequest{JobName: "etl", From: timestamppb.New(f.from), To: timestamppb.New(f.to)})
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("other namespace: code = %v (%v), want NotFound", connect.CodeOf(err), err)
	}
	// A same-named job in team-b sees none of team-a's runs.
	f.h.seedJobRow("team-b", "etl")
	r, err := taskStats(other, &ajsv1.GetTaskStatsRequest{JobName: "etl", From: timestamppb.New(f.from), To: timestamppb.New(f.to)})
	if err != nil || len(r.GetTasks()) != 0 {
		t.Errorf("team-b = %v, %v, want no tasks", r, err)
	}
}
