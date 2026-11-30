package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	if _, err := p.q.UpsertTaskRun(ctx, db.UpsertTaskRunParams{
		NamespaceID: other, RunID: runID, TaskID: "x", Attempt: 1, Status: "running",
	}); err != nil {
		t.Fatal(err)
	}
	if rows, _ := p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: runID}); len(rows) != 2 {
		t.Fatalf("a write from another namespace was stored: %+v", rows)
	}

	// Finish: a non-terminal status is refused; the first terminal write wins.
	if _, err := p.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{NamespaceID: p.ns, ID: runID, Status: "running", FinishedAt: now}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("non-terminal finish: %v, want no row", err)
	}
	// The first terminal write returns the run's start, end and trigger;
	// a repeat returns no row, so a run is counted once.
	row, err := p.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{NamespaceID: p.ns, ID: runID, Status: "failed", Error: text("task a failed"), FinishedAt: done})
	if err != nil || !row.FinishedAt.Time.Equal(done) || !row.StartedAt.Valid || row.TriggeredBy != "api" {
		t.Fatalf("first terminal finish = %+v, %v", row, err)
	}
	if _, err := p.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{NamespaceID: p.ns, ID: runID, Status: "failed", FinishedAt: done}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("repeated finish: %v, want no row", err)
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

func TestIndexUsageAndApprovals(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("usage", []*ajsv1.TaskSpec{llmTask("a")}))
	a := &Activities{Load: p.q, Index: p.q}
	runID := p.newRun(t, map[string]any{})
	other := p.newRun(t, map[string]any{})
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	done := now.Add(time.Second)
	write := func(u TaskAttemptUpdate) {
		t.Helper()
		u.NamespaceID, u.RunID = p.ns.String(), runID.String()
		if err := a.IndexTaskAttempt(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	// 0.0375 and 0.15 USD per million tokens are 37,500 and 150,000 pico-USD
	// per token: 1000*37500 + 200*150000 = 67,500,000 pico-USD.
	failed := &Usage{
		InputTokens: 1000, OutputTokens: 200, CostPusd: pusd(67_500_000), CostComplete: true,
		Model: "stub-model", Provider: "stub",
		Calls: []UsageCall{{Provider: "stub", Model: "stub-model", InputTokens: 1000, OutputTokens: 200, CostPusd: pusd(67_500_000)}},
	}
	write(TaskAttemptUpdate{TaskID: "a", Attempt: 1, Status: "running", StartedAt: &now})
	for range 2 { // a repeated write never adds twice
		write(TaskAttemptUpdate{
			TaskID: "a", Attempt: 1, Status: "failed", StartedAt: &now, FinishedAt: &done,
			Error: "schema", ErrorType: "InvalidModelOutput", Usage: failed,
		})
	}
	unpriced := &Usage{
		InputTokens: 10, OutputTokens: 5, CostComplete: false,
		Calls: []UsageCall{{Provider: "stub", Model: "unpriced", InputTokens: 10, OutputTokens: 5}},
	}
	write(TaskAttemptUpdate{TaskID: "a", Attempt: 2, Status: "running", StartedAt: &now})
	write(TaskAttemptUpdate{TaskID: "a", Attempt: 2, Status: "succeeded", StartedAt: &now, FinishedAt: &done, Outputs: []byte(`{}`), Usage: unpriced})
	// A write without usage leaves the indexed usage alone.
	write(TaskAttemptUpdate{TaskID: "a", Attempt: 2, Status: "succeeded", StartedAt: &now, FinishedAt: &done})
	// Another task of the run, without usage.
	write(TaskAttemptUpdate{TaskID: "b", Attempt: 1, Status: "succeeded", StartedAt: &now, FinishedAt: &done})

	u, err := p.q.GetRunUsage(ctx, db.GetRunUsageParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if u.TotalInputTokens != 1010 || u.TotalOutputTokens != 205 || u.TotalCostPusd != 67_500_000 || u.CostComplete {
		t.Fatalf("run usage %+v", u)
	}
	rows, err := p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].ErrorType.String != "InvalidModelOutput" || rows[0].Model.String != "stub-model" || rows[1].CostPusd.Valid {
		t.Fatalf("rows %+v", rows)
	}
	if u, _ := p.q.GetRunUsage(ctx, db.GetRunUsageParams{NamespaceID: uuid.New(), RunID: runID}); u.TotalInputTokens != 0 || !u.CostComplete {
		t.Fatalf("usage seen from another namespace: %+v", u)
	}
	if u, _ := p.q.GetRunUsage(ctx, db.GetRunUsageParams{NamespaceID: p.ns, RunID: other}); u.TotalInputTokens != 0 || !u.CostComplete {
		t.Fatalf("usage of a run without tasks: %+v", u)
	}

	// Approvals: the first outcome is kept.
	appr := ApprovalUpdate{
		NamespaceID: p.ns.String(), RunID: runID.String(), TaskID: "review", Message: "ok?",
		Status: "waiting", OnTimeout: "reject", RequestedAt: now,
	}
	decided := appr
	decided.Status, decided.DecidedAt, decided.Comment, decided.RequestID = "approved", &done, "fine", "r1"
	decided.DecidedBy = runs.Decider{TokenID: reviewer, Name: "synthetic-reviewer"}
	late := appr
	late.Status, late.DecidedAt = "timed_out", &done
	for _, w := range []ApprovalUpdate{appr, decided, late, appr} {
		if err := a.IndexApproval(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	got, err := p.q.GetApproval(ctx, db.GetApprovalParams{NamespaceID: p.ns, RunID: runID, TaskID: "review"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "approved" || got.DecidedByTokenID == nil || got.DecidedByTokenID.String() != reviewer ||
		got.DecidedByName.String != "synthetic-reviewer" || got.Comment.String != "fine" || !got.DecidedAt.Time.Equal(done) {
		t.Fatalf("approval %+v", got)
	}
	cross := appr
	cross.NamespaceID, cross.TaskID = uuid.NewString(), "other"
	if err := a.IndexApproval(ctx, cross); err != nil {
		t.Fatal(err)
	}
	if list, _ := p.q.ListApprovals(ctx, db.ListApprovalsParams{NamespaceID: p.ns, RunID: runID}); len(list) != 1 {
		t.Fatalf("approvals %+v", list)
	}
}

// TestIndexEventWait writes event waits and looks up stored events in
// Postgres: the first ended status is kept, and lookups are scoped by
// namespace, run and window.
func TestIndexEventWait(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("events", []*ajsv1.TaskSpec{pyTask("a")}))
	a := &Activities{Load: p.q, Index: p.q}
	runID := p.newRun(t, map[string]any{})
	find := FindEventInput{NamespaceID: p.ns.String(), RunID: runID.String(), Name: "month_end_close", Since: time.Now().Add(-time.Hour)}
	if got, err := a.FindEvent(ctx, find); err != nil || got != nil {
		t.Fatalf("before any event: %+v, %v", got, err)
	}
	row, err := p.q.InsertJobEvent(ctx, db.InsertJobEventParams{
		NamespaceID: p.ns, JobID: p.job, Name: "month_end_close", Body: []byte(`{"period":"2026-11"}`), Source: "api",
	})
	if err != nil {
		t.Fatal(err)
	}

	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ended := start.Add(time.Hour)
	eventID := row.ID
	wait := EventWaitUpdate{
		NamespaceID: p.ns.String(), RunID: runID.String(), TaskID: "wait", Name: "month_end_close",
		Since: start.Add(-time.Hour), StartedAt: start, Deadline: start.Add(10 * time.Hour), Status: runs.EventWaiting,
	}
	received := wait
	received.Status, received.EventID, received.EndedAt = runs.EventReceived, eventID.String(), &ended
	late := wait
	late.Status, late.EndedAt = runs.EventTimedOut, &ended
	for _, w := range []EventWaitUpdate{wait, received, late, wait} {
		if err := a.IndexEventWait(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	// Another namespace writes nothing.
	cross := wait
	cross.NamespaceID, cross.TaskID = uuid.NewString(), "other"
	if err := a.IndexEventWait(ctx, cross); err != nil {
		t.Fatal(err)
	}
	list, err := p.q.ListEventWaits(ctx, db.ListEventWaitsParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Status != runs.EventReceived || list[0].EventID == nil || *list[0].EventID != eventID ||
		!list[0].EndedAt.Time.Equal(ended) || list[0].JobID != p.job || !list[0].Since.Equal(wait.Since) {
		t.Fatalf("event waits %+v", list)
	}

	got, err := a.FindEvent(ctx, find)
	if err != nil || got == nil || got.EventID != row.ID.String() || got.Name != "month_end_close" ||
		!got.ReceivedAt.Equal(row.ReceivedAt) || string(got.Body) != `{"period": "2026-11"}` {
		t.Fatalf("found %+v, %v", got, err)
	}
	for name, in := range map[string]FindEventInput{
		"other name":      {NamespaceID: find.NamespaceID, RunID: find.RunID, Name: "payroll_done", Since: find.Since},
		"after the event": {NamespaceID: find.NamespaceID, RunID: find.RunID, Name: find.Name, Since: row.ReceivedAt.Add(time.Second)},
		"other namespace": {NamespaceID: uuid.NewString(), RunID: find.RunID, Name: find.Name, Since: find.Since},
	} {
		if got, err := a.FindEvent(ctx, in); err != nil || got != nil {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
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

func TestIndexRunLate(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	m, reader := newTestMetrics(t)
	a := &Activities{Index: p.q, Metrics: m}
	start := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	due := start.Add(time.Minute)
	running := func(t *testing.T) uuid.UUID {
		t.Helper()
		id := p.newRun(t, map[string]any{})
		if _, err := p.q.OrchestratorMarkRunRunning(ctx, db.OrchestratorMarkRunRunningParams{
			NamespaceID: p.ns, ID: id, StartedAt: start,
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	late := func(t *testing.T, ns, id uuid.UUID, at time.Time) {
		t.Helper()
		if err := a.IndexRunLate(ctx, RunLate{NamespaceID: ns.String(), RunID: id.String(), LateAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	counted := func(t *testing.T, want int64) {
		t.Helper()
		if got := readPoint(t, reader, "ajs_runs_late", map[string]string{"trigger": runs.TriggerAPI}).value; got != want {
			t.Fatalf("ajs_runs_late{trigger=api} = %d, want %d", got, want)
		}
	}

	runID := running(t)
	late(t, p.ns, runID, due)
	if r := p.run(t, runID); !r.LateAt.Valid || !r.LateAt.Time.Equal(due) {
		t.Fatalf("late_at %v, want %v", r.LateAt, due)
	}
	counted(t, 1)

	// A repeated write changes nothing and is not counted again.
	late(t, p.ns, runID, due.Add(time.Hour))
	if r := p.run(t, runID); !r.LateAt.Time.Equal(due) {
		t.Fatalf("late_at %v after a second write, want %v", r.LateAt, due)
	}
	counted(t, 1)

	// A run already over is never flagged.
	done := running(t)
	if _, err := p.q.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{
		NamespaceID: p.ns, ID: done, Status: runs.StatusSucceeded, FinishedAt: start.Add(30 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	late(t, p.ns, done, due)
	if r := p.run(t, done); r.LateAt.Valid {
		t.Fatalf("terminal run flagged late at %v", r.LateAt.Time)
	}
	counted(t, 1)

	// A write scoped to another namespace leaves this namespace's run alone.
	other := running(t)
	late(t, uuid.New(), other, due)
	if r := p.run(t, other); r.LateAt.Valid {
		t.Fatalf("run flagged from another namespace at %v", r.LateAt.Time)
	}
	counted(t, 1)
}

// alertRows returns the dedupe keys of the namespace's queued alerts, with
// their status, as "<dedupe_key>/<status>".
func (p *pg) alertRows(t *testing.T, ns uuid.UUID) []string {
	t.Helper()
	rows, err := p.pool.Query(context.Background(),
		"SELECT dedupe_key || '/' || status FROM notifications WHERE namespace_id = $1 ORDER BY dedupe_key", ns)
	if err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect notifications: %v", err)
	}
	return got
}

// alertSettings stores notification settings for the namespace. The sealed
// URL is synthetic bytes: nothing here sends an alert.
func (p *pg) alertSettings(t *testing.T, ns uuid.UUID, events, jobs []string) {
	t.Helper()
	if jobs == nil {
		jobs = []string{}
	}
	if _, err := p.q.UpsertNotificationSettings(context.Background(), db.UpsertNotificationSettingsParams{
		NamespaceID: ns, SlackUrlSealed: []byte("sealed"), SlackHost: "hooks.slack.com", Events: events, Jobs: jobs,
	}); err != nil {
		t.Fatalf("settings: %v", err)
	}
}

func (p *pg) runningRun(t *testing.T) uuid.UUID {
	t.Helper()
	id := p.newRun(t, map[string]any{})
	if _, err := p.q.OrchestratorMarkRunRunning(context.Background(), db.OrchestratorMarkRunRunningParams{
		NamespaceID: p.ns, ID: id, StartedAt: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (p *pg) indexLate(t *testing.T, id uuid.UUID) {
	t.Helper()
	a := &Activities{Index: p.q}
	if err := a.IndexRunLate(context.Background(), RunLate{
		NamespaceID: p.ns.String(), RunID: id.String(), LateAt: time.Date(2026, 12, 2, 9, 1, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
}

func (p *pg) indexFinished(t *testing.T, id uuid.UUID, status string) {
	t.Helper()
	a := &Activities{Index: p.q}
	if err := a.IndexRunFinished(context.Background(), RunUpdate{
		NamespaceID: p.ns.String(), RunID: id.String(), Status: status, At: time.Date(2026, 12, 2, 9, 2, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
}

func wantAlerts(t *testing.T, got []string, want ...string) {
	t.Helper()
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Fatalf("alerts = %v, want %v", got, want)
	}
}

func TestMarkRunLateQueuesAlert(t *testing.T) {
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	p.alertSettings(t, p.ns, []string{"run_late"}, nil)
	id := p.runningRun(t)
	p.indexLate(t, id)
	wantAlerts(t, p.alertRows(t, p.ns), "run_late:"+id.String()+"/pending")
}

func TestFinishRunFailedQueuesAlert(t *testing.T) {
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	p.alertSettings(t, p.ns, []string{"run_failed"}, nil)
	id := p.runningRun(t)
	p.indexFinished(t, id, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns), "run_failed:"+id.String()+"/pending")
}

func TestFinishRunSucceededOrCancelledQueuesNothing(t *testing.T) {
	for _, status := range []string{runs.StatusSucceeded, runs.StatusCancelled} {
		t.Run(status, func(t *testing.T) {
			p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
			p.alertSettings(t, p.ns, []string{"run_late", "run_failed", "calendar_coverage_ending"}, nil)
			p.indexFinished(t, p.runningRun(t), status)
			wantAlerts(t, p.alertRows(t, p.ns))
		})
	}
}

func TestNoSettingsQueuesNothing(t *testing.T) {
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	late, failed := p.runningRun(t), p.runningRun(t)
	p.indexLate(t, late)
	p.indexFinished(t, failed, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns))
	if r := p.run(t, late); !r.LateAt.Valid {
		t.Fatal("the late flag must be written without settings")
	}
	if r := p.run(t, failed); r.Status != runs.StatusFailed {
		t.Fatalf("status %s, want failed", r.Status)
	}
}

func TestEventNotSelectedQueuesNothing(t *testing.T) {
	tests := []struct {
		name   string
		events []string
		late   bool
	}{
		{"late with only failed selected", []string{"run_failed"}, true},
		{"failed with only late selected", []string{"run_late"}, false},
		{"failed with only coverage selected", []string{"calendar_coverage_ending"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
			p.alertSettings(t, p.ns, tc.events, nil)
			id := p.runningRun(t)
			if tc.late {
				p.indexLate(t, id)
			} else {
				p.indexFinished(t, id, runs.StatusFailed)
			}
			wantAlerts(t, p.alertRows(t, p.ns))
		})
	}
}

func TestJobFilterSkipsOtherJobs(t *testing.T) {
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	events := []string{"run_late", "run_failed"}

	p.alertSettings(t, p.ns, events, []string{"another-job"})
	id := p.runningRun(t)
	p.indexLate(t, id)
	p.indexFinished(t, id, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns))

	// The run's own job in the filter queues the alerts.
	p.alertSettings(t, p.ns, events, []string{"another-job", "idx"})
	id = p.runningRun(t)
	p.indexLate(t, id)
	p.indexFinished(t, id, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns), "run_failed:"+id.String()+"/pending", "run_late:"+id.String()+"/pending")
}

func TestRepeatedWriteQueuesOnce(t *testing.T) {
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	p.alertSettings(t, p.ns, []string{"run_late", "run_failed"}, nil)
	id := p.runningRun(t)
	for range 2 {
		p.indexLate(t, id)
	}
	for range 2 {
		p.indexFinished(t, id, runs.StatusFailed)
	}
	wantAlerts(t, p.alertRows(t, p.ns), "run_failed:"+id.String()+"/pending", "run_late:"+id.String()+"/pending")
}

func TestLateFlagAndAlertCommitTogether(t *testing.T) {
	// late_at is set exactly when the alert row exists, read in one snapshot.
	tests := []struct {
		name     string
		settings bool
		want     bool
	}{{"selected", true, true}, {"not selected", false, false}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
			if tc.settings {
				p.alertSettings(t, p.ns, []string{"run_late"}, nil)
			}
			id := p.runningRun(t)
			p.indexLate(t, id)
			var lateSet, queued bool
			if err := p.pool.QueryRow(context.Background(),
				`SELECT r.late_at IS NOT NULL,
				        EXISTS (SELECT 1 FROM notifications n WHERE n.namespace_id = r.namespace_id AND n.run_id = r.id)
				 FROM runs r WHERE r.id = $1`, id).Scan(&lateSet, &queued); err != nil {
				t.Fatal(err)
			}
			if !lateSet || queued != tc.want {
				t.Fatalf("late_at set %v, alert queued %v; want true, %v", lateSet, queued, tc.want)
			}
		})
	}
}

func TestAlertsStayInTheirNamespace(t *testing.T) {
	ctx := context.Background()
	p := newPG(t, spec("idx", []*ajsv1.TaskSpec{pyTask("a")}))
	b, err := p.q.EnsureNamespace(ctx, "team-b")
	if err != nil {
		t.Fatal(err)
	}
	// Only namespace B has settings; A's runs must not queue anything.
	p.alertSettings(t, b.ID, []string{"run_late", "run_failed"}, nil)
	id := p.runningRun(t)
	p.indexLate(t, id)
	p.indexFinished(t, id, runs.StatusFailed)
	wantAlerts(t, p.alertRows(t, p.ns))
	wantAlerts(t, p.alertRows(t, b.ID))
}
