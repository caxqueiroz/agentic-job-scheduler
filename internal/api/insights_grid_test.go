package api_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// gridSpec is a job spec with the tasks in order; each task depends on the
// ones listed in deps.
func gridSpec(t *testing.T, tasks []string, deps map[string][]string) string {
	t.Helper()
	var ts, es []any
	for _, id := range tasks {
		ts = append(ts, map[string]any{"id": id})
		for _, d := range deps[id] {
			es = append(es, map[string]any{"from": d, "to": id})
		}
	}
	b, err := json.Marshal(map[string]any{"spec_format": 1, "name": "grid", "tasks": ts, "edges": es})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// seedGridJob inserts a job whose versions have the given specs (version 1
// first) and returns the job ID and the version IDs.
func (h *harness) seedGridJob(ns, name string, specs ...string) (uuid.UUID, []uuid.UUID) {
	h.t.Helper()
	ctx := context.Background()
	nsID := h.namespaceUUID(ns)
	var jobID uuid.UUID
	if err := h.pool.QueryRow(ctx,
		"INSERT INTO jobs (namespace_id, name, latest_version) VALUES ($1, $2, $3) RETURNING id", nsID, name, len(specs)).Scan(&jobID); err != nil {
		h.t.Fatalf("insert job: %v", err)
	}
	ids := make([]uuid.UUID, len(specs))
	for i, spec := range specs {
		if err := h.pool.QueryRow(ctx,
			"INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest) VALUES ($1, $2, $3, $4::jsonb, 'ref', decode(repeat('00', 32), 'hex')) RETURNING id",
			nsID, jobID, i+1, spec).Scan(&ids[i]); err != nil {
			h.t.Fatalf("insert version: %v", err)
		}
	}
	return jobID, ids
}

// seedGridRun inserts a succeeded run created at created and returns its ID.
func (h *harness) seedGridRun(ns string, jobID, versionID uuid.UUID, created time.Time) uuid.UUID {
	h.t.Helper()
	var id uuid.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id, created_at, started_at, finished_at)
		 VALUES ($1, $2, $3, 'succeeded', gen_random_uuid()::text, $4, $4, $4) RETURNING id`,
		h.namespaceUUID(ns), jobID, versionID, created).Scan(&id); err != nil {
		h.t.Fatalf("insert run: %v", err)
	}
	return id
}

func (h *harness) seedGridTask(ns string, runID uuid.UUID, task string, attempt int, status string, started time.Time) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, started_at, finished_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6::timestamptz + interval '1 second')`,
		h.namespaceUUID(ns), runID, task, attempt, status, started); err != nil {
		h.t.Fatalf("insert task run: %v", err)
	}
}

func taskGrid(t *testing.T, c clients, req *ajsv1.GetTaskGridRequest) (*ajsv1.GetTaskGridResponse, error) {
	t.Helper()
	resp, err := c.insights.GetTaskGrid(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func gridRowIDs(r *ajsv1.GetTaskGridResponse) []string {
	var out []string
	for _, row := range r.GetRows() {
		out = append(out, row.GetTaskId())
	}
	return out
}

func TestTaskGridOrderAndUnion(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	v1 := gridSpec(t, []string{"a", "b"}, map[string][]string{"b": {"a"}})
	v2 := gridSpec(t, []string{"a", "b", "c"}, map[string][]string{"c": {"a"}, "b": {"c"}})
	job, vs := h.seedGridJob("team-a", "etl", v1, v2)

	var ids []uuid.UUID
	for i, v := range []uuid.UUID{vs[0], vs[0], vs[1]} {
		run := h.seedGridRun("team-a", job, v, now.Add(time.Duration(i)*time.Hour))
		ids = append(ids, run)
		tasks := []string{"a", "b"}
		if v == vs[1] {
			tasks = []string{"a", "c", "b"}
		}
		for _, task := range tasks {
			h.seedGridTask("team-a", run, task, 1, "succeeded", now.Add(time.Duration(i)*time.Hour))
		}
	}

	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := gridRowIDs(r), []string{"a", "c", "b"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	if len(r.GetRuns()) != 3 {
		t.Fatalf("runs = %d", len(r.GetRuns()))
	}
	for i, run := range r.GetRuns() {
		if run.GetId() != ids[i].String() {
			t.Fatalf("run %d = %s, want oldest first %s", i, run.GetId(), ids[i])
		}
	}
	cRow := r.GetRows()[1]
	if len(cRow.GetCells()) != 3 {
		t.Fatalf("cells = %d", len(cRow.GetCells()))
	}
	for i, want := range []ajsv1.TaskRunStatus{
		ajsv1.TaskRunStatus_TASK_RUN_STATUS_UNSPECIFIED, ajsv1.TaskRunStatus_TASK_RUN_STATUS_UNSPECIFIED, ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
	} {
		if got := cRow.GetCells()[i].GetStatus(); got != want {
			t.Errorf("c cell %d = %v, want %v", i, got, want)
		}
	}
	a := r.GetRows()[0].GetCells()[0]
	if a.GetAttempts() != 1 || a.GetInstances() != 0 || a.GetStartedAt() == nil || a.GetFinishedAt() == nil || a.GetReused() {
		t.Errorf("a cell = %v", a)
	}
}

func TestTaskGridTasksOnlyOlderVersionsHad(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl",
		gridSpec(t, []string{"a", "old"}, map[string][]string{"old": {"a"}}),
		gridSpec(t, []string{"a", "new"}, map[string][]string{"new": {"a"}}))
	r1 := h.seedGridRun("team-a", job, vs[0], now)
	h.seedGridTask("team-a", r1, "a", 1, "succeeded", now)
	h.seedGridTask("team-a", r1, "old", 1, "succeeded", now)

	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := gridRowIDs(r), []string{"a", "new", "old"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}

func TestTaskGridUnparseableLatestSpec(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", `{}`)
	run := h.seedGridRun("team-a", job, vs[0], now)
	h.seedGridTask("team-a", run, "z", 1, "succeeded", now)
	h.seedGridTask("team-a", run, "b", 1, "failed", now.Add(time.Second))

	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := gridRowIDs(r), []string{"z", "b"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want first-seen %v", got, want)
	}
}

func TestTaskGridFirstSeenFollowsRunOrder(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", `{}`)
	var want []string
	for i := 0; i < 8; i++ {
		task := "t" + string(rune('0'+i))
		want = append(want, task)
		run := h.seedGridRun("team-a", job, vs[0], now.Add(time.Duration(i)*time.Hour))
		h.seedGridTask("team-a", run, task, 1, "succeeded", now)
	}
	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got := gridRowIDs(r); !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want oldest run first %v", got, want)
	}
}

func TestTaskGridFanOut(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"m"}, nil))
	run := h.seedGridRun("team-a", job, vs[0], now)
	h.seedGridTask("team-a", run, "m[0]", 1, "succeeded", now)
	h.seedGridTask("team-a", run, "m[1]", 1, "failed", now)
	h.seedGridTask("team-a", run, "m[1]", 2, "failed", now.Add(time.Minute))
	h.seedGridTask("team-a", run, "m[2]", 1, "succeeded", now)

	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := gridRowIDs(r), []string{"m"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	cell := r.GetRows()[0].GetCells()[0]
	if cell.GetStatus() != ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED || cell.GetInstances() != 3 || cell.GetAttempts() != 2 {
		t.Errorf("cell = %v", cell)
	}
	if !cell.GetStartedAt().AsTime().Equal(now) || !cell.GetFinishedAt().AsTime().Equal(now.Add(time.Minute+time.Second)) {
		t.Errorf("times = %v .. %v", cell.GetStartedAt().AsTime(), cell.GetFinishedAt().AsTime())
	}
}

func TestTaskGridReused(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"a"}, nil))
	r1 := h.seedGridRun("team-a", job, vs[0], now)
	r2 := h.seedGridRun("team-a", job, vs[0], now.Add(time.Hour))
	h.seedGridTask("team-a", r1, "a", 1, "succeeded", now)
	h.seedGridTask("team-a", r2, "a", 1, "succeeded", now)
	if _, err := h.pool.Exec(context.Background(), `UPDATE task_runs SET reused_from_run_id = $1 WHERE run_id = $2`, r1, r2); err != nil {
		t.Fatal(err)
	}
	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	cells := r.GetRows()[0].GetCells()
	if cells[0].GetReused() || !cells[1].GetReused() {
		t.Errorf("reused = %v, %v", cells[0].GetReused(), cells[1].GetReused())
	}
}

func TestTaskGridLimits(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	now := time.Now().UTC().Truncate(time.Second)
	job, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"a"}, nil))
	for i := 0; i < 30; i++ {
		run := h.seedGridRun("team-a", job, vs[0], now.Add(time.Duration(i)*time.Minute))
		h.seedGridTask("team-a", run, "a", 1, "succeeded", now)
	}
	// Another namespace's job of the same name and its run.
	other, ovs := h.seedGridJob("team-b", "etl", gridSpec(t, []string{"x"}, nil))
	orun := h.seedGridRun("team-b", other, ovs[0], now)
	h.seedGridTask("team-b", orun, "x", 1, "failed", now)

	if _, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl", Runs: 101}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("runs 101: %v", err)
	}
	if _, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl", Runs: -1}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("runs -1: %v", err)
	}
	if _, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "nope"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown job: %v", err)
	}
	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetRuns()) != 25 || len(r.GetRows()[0].GetCells()) != 25 {
		t.Fatalf("default runs = %d", len(r.GetRuns()))
	}
	if !r.GetRuns()[0].GetCreatedAt().AsTime().Equal(now.Add(5 * time.Minute)) {
		t.Errorf("oldest shown = %v, want the 25 newest", r.GetRuns()[0].GetCreatedAt().AsTime())
	}
	if got := gridRowIDs(r); !slices.Equal(got, []string{"a"}) {
		t.Errorf("rows = %v: another namespace leaked", got)
	}
	r, err = taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl", Runs: 3})
	if err != nil || len(r.GetRuns()) != 3 {
		t.Fatalf("runs 3: %v %v", r, err)
	}
}

func TestTaskGridNoRuns(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	h.seedGridJob("team-a", "etl", gridSpec(t, []string{"a", "b"}, map[string][]string{"b": {"a"}}))
	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetRuns()) != 0 {
		t.Errorf("runs = %v", r.GetRuns())
	}
}

func TestTaskGridRunningDurationUsesInjectedClock(t *testing.T) {
	clock := &lateClock{now: time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)}
	h := newHarness(t, func(d *api.Deps) { d.Now = clock.Now })
	c := h.clients(h.token("team-a", auth.ScopeRead))
	jobID, vs := h.seedGridJob("team-a", "etl", gridSpec(t, []string{"a"}, nil))
	started := clock.now.Add(-90 * time.Second)
	id := h.seedGridRun("team-a", jobID, vs[0], started)
	if _, err := h.pool.Exec(context.Background(),
		"UPDATE runs SET status = 'running', finished_at = NULL WHERE id = $1", id); err != nil {
		t.Fatal(err)
	}
	r, err := taskGrid(t, c, &ajsv1.GetTaskGridRequest{JobName: "etl"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.GetRuns()[0].GetDuration().AsDuration(); got != 90*time.Second {
		t.Fatalf("running duration = %v, want 1m30s", got)
	}
}
