package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

// pg is a migrated database holding one namespace, job and version.
type pg struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	ns      uuid.UUID
	job     uuid.UUID
	version uuid.UUID
}

func newPG(t *testing.T, s *ajsv1.JobSpec) *pg {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)
	ns, err := q.EnsureNamespace(ctx, "team-a")
	if err != nil {
		t.Fatalf("namespace: %v", err)
	}
	if err := q.EnsureJob(ctx, db.EnsureJobParams{NamespaceID: ns.ID, Name: s.GetName()}); err != nil {
		t.Fatalf("job: %v", err)
	}
	job, err := q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: ns.ID, Name: s.GetName()})
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	data, err := protojson.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	v, err := q.InsertJobVersion(ctx, db.InsertJobVersionParams{
		NamespaceID: ns.ID, JobID: job.ID, Version: 1, Spec: data, CodeRef: "image:1", SpecDigest: sum[:],
	})
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	return &pg{pool: pool, q: q, ns: ns.ID, job: job.ID, version: v.ID}
}

func (p *pg) newRun(t *testing.T, inputs map[string]any) uuid.UUID {
	t.Helper()
	data, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	if _, err := p.q.InsertRun(context.Background(), db.InsertRunParams{
		ID: id, NamespaceID: p.ns, JobID: p.job, JobVersionID: p.version, Inputs: data, WorkflowID: runs.WorkflowID(id),
		TriggeredBy: runs.TriggerAPI,
	}); err != nil {
		t.Fatalf("insert run: %v", err)
	}
	return id
}

func (p *pg) run(t *testing.T, id uuid.UUID) db.GetRunRow {
	t.Helper()
	r, err := p.q.GetRun(context.Background(), db.GetRunParams{NamespaceID: p.ns, ID: id})
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	return r
}

func (p *pg) taskRows(t *testing.T, id uuid.UUID) map[string]string {
	t.Helper()
	rows, err := p.q.ListTaskRuns(context.Background(), db.ListTaskRunsParams{NamespaceID: p.ns, RunID: id})
	if err != nil {
		t.Fatalf("list task runs: %v", err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.TaskID+"#"+strconv.Itoa(int(r.Attempt))] = r.Status
	}
	return out
}

func TestIndexQueries(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	a := &Activities{Load: p.q, Index: p.q}
	runID := p.newRun(t, map[string]any{})
	other := uuid.New()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	// Another namespace cannot touch the run.
	if n, err := p.q.OrchestratorMarkRunRunning(ctx, db.OrchestratorMarkRunRunningParams{NamespaceID: other, ID: runID, StartedAt: now}); err != nil || n != 0 {
		t.Fatalf("cross-namespace mark running: %d, %v", n, err)
	}
	if err := a.IndexRunStarted(ctx, RunUpdate{NamespaceID: p.ns.String(), RunID: runID.String(), At: now}); err != nil {
		t.Fatal(err)
	}
	if r := p.run(t, runID); r.Status != runs.StatusRunning || !r.StartedAt.Time.Equal(now) {
		t.Fatalf("after start: %s %v", r.Status, r.StartedAt)
	}

	// Task attempts: repeated writes are harmless; a terminal status stays.
	upd := TaskAttemptUpdate{NamespaceID: p.ns.String(), RunID: runID.String(), TaskID: "a", Attempt: 1, Status: "running", StartedAt: &now}
	for range 2 {
		if err := a.IndexTaskAttempt(ctx, upd); err != nil {
			t.Fatal(err)
		}
	}
	done := now.Add(time.Second)
	upd.Status, upd.FinishedAt, upd.Error = "failed", &done, "boom"
	if err := a.IndexTaskAttempt(ctx, upd); err != nil {
		t.Fatal(err)
	}
	upd.Status, upd.FinishedAt, upd.Error = "running", nil, ""
	if err := a.IndexTaskAttempt(ctx, upd); err != nil {
		t.Fatal(err)
	}
	rows, err := p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "failed" || rows[0].Error.String != "boom" || !rows[0].FinishedAt.Time.Equal(done) {
		t.Fatalf("task rows %+v", rows)
	}
	// A succeeded attempt stores its outputs.
	ok := TaskAttemptUpdate{NamespaceID: p.ns.String(), RunID: runID.String(), TaskID: "a", Attempt: 2,
		Status: "succeeded", StartedAt: &now, FinishedAt: &done, Outputs: []byte(`{"n":1,"s":"x"}`)}
	if err := a.IndexTaskAttempt(ctx, ok); err != nil {
		t.Fatal(err)
	}
	rows, err = p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || string(rows[1].Outputs) != `{"n": 1, "s": "x"}` || rows[0].Outputs != nil {
		t.Fatalf("task rows after success %+v", rows)
	}
	if err := p.q.UpsertTaskRun(ctx, db.UpsertTaskRunParams{
		NamespaceID: other, RunID: runID, TaskID: "x", Attempt: 1, Status: "running",
	}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: runID}); len(rows) != 2 {
		t.Fatalf("a write from another namespace was stored: %+v", rows)
	}

	// Finish: a non-terminal status is refused; the first terminal write wins.
	if n, err := p.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{NamespaceID: p.ns, ID: runID, Status: "running", FinishedAt: now}); err != nil || n != 0 {
		t.Fatalf("non-terminal finish: %d, %v", n, err)
	}
	if err := a.IndexRunFinished(ctx, RunUpdate{NamespaceID: p.ns.String(), RunID: runID.String(), Status: "failed", Error: "task a failed", At: done}); err != nil {
		t.Fatal(err)
	}
	if err := a.IndexRunFinished(ctx, RunUpdate{NamespaceID: p.ns.String(), RunID: runID.String(), Status: "succeeded", At: done.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r := p.run(t, runID)
	if r.Status != runs.StatusFailed || r.Error.String != "task a failed" || !r.FinishedAt.Time.Equal(done) {
		t.Fatalf("after finish: %s %q %v", r.Status, r.Error.String, r.FinishedAt)
	}
}

func TestIndexKeepsCancelling(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	runID := p.newRun(t, map[string]any{})
	if _, err := p.q.RequestRunCancel(ctx, db.RequestRunCancelParams{NamespaceID: p.ns, ID: runID}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.q.OrchestratorMarkRunRunning(ctx, db.OrchestratorMarkRunRunningParams{NamespaceID: p.ns, ID: runID, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if r := p.run(t, runID); r.Status != runs.StatusCancelling || !r.StartedAt.Valid {
		t.Fatalf("status %s, started %v", r.Status, r.StartedAt)
	}
}

func TestLoadRunFromPostgres(t *testing.T) {
	ctx := context.Background()
	s := spec("loader", []*ajsv1.TaskSpec{pyTask("a")})
	p := newPG(t, s)
	runID := p.newRun(t, map[string]any{"ticket": "synthetic"})
	a := &Activities{Load: p.q, Index: p.q, Config: Config{DefaultRunTimeout: time.Hour}}
	res, err := a.LoadRun(ctx, LoadRunInput{NamespaceID: p.ns.String(), RunID: runID.String(), JobVersionID: p.version.String()})
	if err != nil {
		t.Fatal(err)
	}
	if res.TaskQueue != TaskQueueFor(p.ns.String(), "loader") || res.JobName != "loader" ||
		res.DefaultRunTimeout != time.Hour || res.DefaultStartToClose != defaultStartToClose {
		t.Fatalf("result %+v", res)
	}
	if string(res.Inputs) != `{"ticket": "synthetic"}` && string(res.Inputs) != `{"ticket":"synthetic"}` {
		t.Fatalf("inputs %s", res.Inputs)
	}
	// Another namespace sees nothing.
	if _, err := a.LoadRun(ctx, LoadRunInput{NamespaceID: uuid.NewString(), RunID: runID.String(), JobVersionID: p.version.String()}); err == nil {
		t.Fatal("want not found across namespaces")
	}
	if _, err := a.LoadRun(ctx, LoadRunInput{NamespaceID: p.ns.String(), RunID: runID.String(), JobVersionID: uuid.NewString()}); err == nil {
		t.Fatal("want an error for a version the run does not use")
	}
}
