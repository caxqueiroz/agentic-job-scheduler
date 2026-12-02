package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

// sqlTap remembers the SQL text and arguments of the last query a pool ran,
// so the test explains exactly what the generated code sends.
type sqlTap struct {
	mu   sync.Mutex
	sql  string
	args []any
}

func (s *sqlTap) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sql, s.args = d.SQL, d.Args
	return ctx
}

func (s *sqlTap) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (s *sqlTap) last() (string, []any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sql, s.args
}

// planNode is the part of an EXPLAIN (FORMAT JSON) node the test reads.
type planNode struct {
	NodeType string     `json:"Node Type"`
	Relation string     `json:"Relation Name"`
	Plans    []planNode `json:"Plans"`

	// Set by EXPLAIN (ANALYZE).
	ActualRows  float64 `json:"Actual Rows"`
	ActualLoops float64 `json:"Actual Loops"`
	RowsRemoved float64 `json:"Rows Removed by Filter"`

	IndexName string `json:"Index Name,omitempty"`
	IndexCond string `json:"Index Cond,omitempty"`
	Filter    string `json:"Filter,omitempty"`
}

// indexScansOn returns the index scan nodes on one table.
func indexScansOn(n planNode, table string) []planNode {
	var out []planNode
	if n.Relation == table && n.IndexName != "" {
		out = append(out, n)
	}
	for _, c := range n.Plans {
		out = append(out, indexScansOn(c, table)...)
	}
	return out
}

// rowsExamined sums the rows the nodes on one table produced or filtered out,
// across all loops: how much of the table the plan really read.
func rowsExamined(n planNode, table string) float64 {
	var total float64
	if n.Relation == table {
		total += (n.ActualRows + n.RowsRemoved) * n.ActualLoops
	}
	for _, c := range n.Plans {
		total += rowsExamined(c, table)
	}
	return total
}

// queryRower is a pool or a transaction.
type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// explainAnalyze executes the query the tap last saw under EXPLAIN (ANALYZE,
// BUFFERS) on pool (or a transaction) and returns the plan root and its
// pretty text.
func explainAnalyze(ctx context.Context, t *testing.T, pool queryRower, tap *sqlTap) (planNode, string) {
	t.Helper()
	q, args := tap.last()
	var raw []byte
	if err := pool.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+q, args...).Scan(&raw); err != nil {
		t.Fatalf("explain analyze: %v", err)
	}
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("plan json: %v", err)
	}
	pretty, _ := json.MarshalIndent(doc[0].Plan, "", " ")
	return doc[0].Plan, string(pretty)
}

func seqScans(n planNode, tables ...string) []string {
	var out []string
	if n.NodeType == "Seq Scan" {
		for _, t := range tables {
			if n.Relation == t {
				out = append(out, t)
			}
		}
	}
	for _, c := range n.Plans {
		out = append(out, seqScans(c, tables...)...)
	}
	return out
}

// explain runs the query the tap last saw under EXPLAIN (ANALYZE) and returns
// the plan root, the pretty plan text and the elapsed time.
func explain(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tap *sqlTap) (planNode, string, time.Duration) {
	t.Helper()
	q, args := tap.last()
	start := time.Now()
	var raw []byte
	if err := pool.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+q, args...).Scan(&raw); err != nil {
		t.Fatalf("explain: %v", err)
	}
	elapsed := time.Since(start)
	var doc []struct {
		Plan planNode `json:"Plan"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("plan json: %v", err)
	}
	pretty, _ := json.MarshalIndent(doc[0].Plan, "", " ")
	return doc[0].Plan, string(pretty), elapsed
}

const seedInsights = `
WITH ns AS (
    INSERT INTO namespaces (name) VALUES ('plan-a'), ('plan-b') RETURNING id, name
), jb AS (
    INSERT INTO jobs (namespace_id, name)
    SELECT ns.id, 'job-' || g FROM ns, generate_series(1, 200) g
    WHERE ns.name = 'plan-a' OR g <= 20
    RETURNING id, namespace_id, name
), ver AS (
    INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest)
    SELECT namespace_id, id, 1, '{}'::jsonb, 'ref', '\x0000000000000000000000000000000000000000000000000000000000000000'::bytea
    FROM jb RETURNING id, namespace_id, job_id
), jr AS (
    SELECT jb.namespace_id, jb.id AS job_id, ver.id AS version_id,
        row_number() OVER (PARTITION BY jb.namespace_id ORDER BY jb.name) AS rn,
        ns.name AS ns_name
    FROM jb JOIN ver ON ver.job_id = jb.id JOIN ns ON ns.id = jb.namespace_id
), src AS (
    SELECT 'plan-a' AS ns_name, g, 200 AS njobs, 50000 AS total FROM generate_series(1, 50000) g
    UNION ALL
    SELECT 'plan-b', g, 20, 5000 FROM generate_series(1, 5000) g
)
INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id, temporal_run_id, created_at, started_at, finished_at, late_at)
SELECT jr.namespace_id, jr.job_id, jr.version_id,
    CASE WHEN src.ns_name = 'plan-a' AND src.g > 49980 THEN (ARRAY['pending', 'running', 'cancelling'])[src.g % 3 + 1]
         WHEN src.g % 10 IN (6, 7) THEN 'failed'
         WHEN src.g % 10 = 8 THEN 'cancelled'
         ELSE 'succeeded' END,
    'wf-' || src.ns_name || '-' || src.g,
    NULL,
    now() - (src.total - src.g) * interval '90 days' / src.total,
    now() - (src.total - src.g) * interval '90 days' / src.total + interval '1 second',
    now() - (src.total - src.g) * interval '90 days' / src.total + interval '1 minute',
    CASE WHEN src.g % 50 = 0 THEN now() END
FROM src JOIN jr ON jr.ns_name = src.ns_name AND jr.rn = src.g % src.njobs + 1;

UPDATE runs SET started_at = NULL, finished_at = NULL
WHERE status IN ('pending', 'running', 'cancelling');

INSERT INTO task_runs (namespace_id, run_id, task_id, status, created_at)
SELECT r.namespace_id, r.id, 'task', 'succeeded', r.created_at
FROM runs r JOIN namespaces n ON n.id = r.namespace_id
WHERE n.name = 'plan-a' AND r.status = 'succeeded' AND right(r.workflow_id, 1) = '0';

INSERT INTO approvals (namespace_id, run_id, task_id, status, requested_at)
SELECT r.namespace_id, r.id, 'gate', CASE WHEN right(r.workflow_id, 4) = '5000' THEN 'waiting' ELSE 'approved' END, r.created_at
FROM runs r JOIN namespaces n ON n.id = r.namespace_id
WHERE n.name = 'plan-a' AND right(r.workflow_id, 2) = '25';
`

// TestInsightsQueryPlans explains the PR 2 queries on 50k seeded runs. The
// selective ones must not scan runs or task_runs in full; the broad
// aggregates may, and only have to finish in time.
func TestInsightsQueryPlans(t *testing.T) {
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	tap := &sqlTap{}
	cfg.ConnConfig.Tracer = tap
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	if _, err := pool.Exec(ctx, seedInsights); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var nsA uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT id FROM namespaces WHERE name = 'plan-a'").Scan(&nsA); err != nil {
		t.Fatal(err)
	}
	rows, err := pool.Query(ctx, "SELECT id FROM jobs WHERE namespace_id = $1 ORDER BY name", nsA)
	if err != nil {
		t.Fatal(err)
	}
	var allJobs []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		allJobs = append(allJobs, id)
	}
	rows.Close()
	if len(allJobs) != 200 {
		t.Fatalf("seeded %d jobs, want 200", len(allJobs))
	}
	var nRuns int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM runs").Scan(&nRuns); err != nil || nRuns != 55000 {
		t.Fatalf("seeded %d runs (%v), want 55000", nRuns, err)
	}

	oneJob := allJobs[7]
	for _, stmt := range seedJobTabs {
		if _, err := pool.Exec(ctx, stmt, nsA, oneJob); err != nil {
			t.Fatalf("seed job tabs: %v", err)
		}
	}
	var nsB, jobB uuid.UUID
	if err := pool.QueryRow(ctx, "SELECT n.id, (SELECT id FROM jobs WHERE namespace_id = n.id ORDER BY name LIMIT 1) FROM namespaces n WHERE n.name = 'plan-b'").Scan(&nsB, &jobB); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range seedOpenWaits {
		if _, err := pool.Exec(ctx, stmt, nsB, jobB); err != nil {
			t.Fatalf("seed open waits: %v", err)
		}
	}
	if _, err := pool.Exec(ctx, seedFailureClasses); err != nil {
		t.Fatalf("seed failure classes: %v", err)
	}
	if _, err := pool.Exec(ctx, "ANALYZE"); err != nil {
		t.Fatalf("analyze: %v", err)
	}
	var jobRuns int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM runs WHERE job_id = $1", oneJob).Scan(&jobRuns); err != nil || jobRuns < 200 || jobRuns > 300 {
		t.Fatalf("selected job has %d runs (%v), want about 250", jobRuns, err)
	}
	var nWaits, nEvents int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM event_waits WHERE job_id = $1), (SELECT count(*) FROM job_events WHERE job_id = $1)", oneJob).Scan(&nWaits, &nEvents); err != nil || nWaits < 200 || nEvents < 200 {
		t.Fatalf("selected job has %d waits and %d events (%v)", nWaits, nEvents, err)
	}
	runIDs, err := recentRunIDs(ctx, pool, nsA, oneJob, 25)
	if err != nil {
		t.Fatal(err)
	}

	q := db.New(pool)
	now := time.Now()

	tests := []struct {
		name     string
		selected bool // true: no Seq Scan on runs or task_runs
		run      func() error
	}{
		{"ListRecentRunsForJobs", true, func() error {
			_, err := q.ListRecentRunsForJobs(ctx, db.ListRecentRunsForJobsParams{NamespaceID: nsA, JobIds: allJobs[:10], PerJob: 25})
			return err
		}},
		{"CountRunOutcomesForJobs 10 jobs 30d", true, func() error {
			_, err := q.CountRunOutcomesForJobs(ctx, db.CountRunOutcomesForJobsParams{NamespaceID: nsA, JobIds: allJobs[:10], FromTime: now.AddDate(0, 0, -30)})
			return err
		}},
		{"GetRunStats one job 90d day", true, func() error {
			_, err := q.GetRunStats(ctx, db.GetRunStatsParams{Tz: "UTC", Bucket: "day", NamespaceID: nsA, FromTime: now.AddDate(0, 0, -90), ToTime: now.Add(time.Hour), JobID: &oneJob})
			return err
		}},
		{"ListJobsWithLiveRuns", true, func() error {
			_, err := q.ListJobsWithLiveRuns(ctx, nsA)
			return err
		}},
		{"ListRuns waiting_for_approval", true, func() error {
			_, err := q.ListWaitingRuns(ctx, db.ListWaitingRunsParams{
				NamespaceID: nsA, Statuses: []string{}, Triggers: []string{}, WaitingForApproval: true,
				CursorCreatedAt: now, CursorID: uuid.Nil, RowLimit: 50,
			})
			return err
		}},
		{"GetRunStats all jobs 30d (broad)", false, func() error {
			_, err := q.GetRunStats(ctx, db.GetRunStatsParams{Tz: "UTC", Bucket: "day", NamespaceID: nsA, FromTime: now.AddDate(0, 0, -30), ToTime: now.Add(time.Hour)})
			return err
		}},
		{"CountRunOutcomesForJobs 200 jobs (broad)", false, func() error {
			_, err := q.CountRunOutcomesForJobs(ctx, db.CountRunOutcomesForJobsParams{NamespaceID: nsA, JobIds: allJobs, FromTime: now.AddDate(0, 0, -90)})
			return err
		}},
		// Every job over 7 days reads 14 days of runs (the previous period too).
		{"GetJobStats all jobs 7d", true, func() error {
			_, err := q.GetJobStats(ctx, db.GetJobStatsParams{NamespaceID: nsA, FromTime: now.AddDate(0, 0, -7), ToTime: now.Add(time.Hour), PrevFrom: now.AddDate(0, 0, -14)})
			return err
		}},
		{"GetJobStats all jobs 30d (broad)", false, func() error {
			_, err := q.GetJobStats(ctx, db.GetJobStatsParams{NamespaceID: nsA, FromTime: now.AddDate(0, 0, -30), ToTime: now.Add(time.Hour), PrevFrom: now.AddDate(0, 0, -60)})
			return err
		}},
	}
	// This PR's queries: selective, bounded by the job (or the 25 runs), and
	// never reading more of runs or task_runs than that.
	planCases := []struct {
		name          string
		maxRuns       float64 // rows examined on runs, 0: runs is not read
		maxTaskRuns   float64
		maxJobEvents  float64
		maxEventWaits float64
		minRuns       float64 // the case must really read these, so it cannot go vacuous
		minEventWaits float64
		run           func() error
	}{
		{name: "ListTaskRunsForRuns 25 runs", maxTaskRuns: 25 * 4, run: func() error {
			_, err := q.ListTaskRunsForRuns(ctx, db.ListTaskRunsForRunsParams{NamespaceID: nsA, RunIds: runIDs})
			return err
		}},
		{name: "GetTaskStats one job 30d", maxRuns: 2000, maxTaskRuns: 2000, run: func() error {
			_, err := q.GetTaskStats(ctx, db.GetTaskStatsParams{
				NamespaceID: nsA, JobID: oneJob, FromTime: now.AddDate(0, 0, -30), ToTime: now.Add(time.Hour), PrevFrom: now.AddDate(0, 0, -60),
			})
			return err
		}},
		{name: "ListJobEvents one job", maxJobEvents: 60, run: func() error {
			_, err := q.ListJobEvents(ctx, db.ListJobEventsParams{NamespaceID: nsA, JobID: oneJob, RowLimit: 51})
			return err
		}},
		{name: "ListJobEvents one job and name", maxJobEvents: 60, run: func() error {
			_, err := q.ListJobEvents(ctx, db.ListJobEventsParams{NamespaceID: nsA, JobID: oneJob, Name: "close", RowLimit: 51})
			return err
		}},
		{name: "ListJobEventWaits one job", maxRuns: 120, maxEventWaits: 120, run: func() error {
			_, err := q.ListJobEventWaits(ctx, db.ListJobEventWaitsParams{NamespaceID: nsA, JobID: oneJob, RowLimit: 51})
			return err
		}},
		{name: "ListJobEventWaits one job open only", maxRuns: 30, maxEventWaits: 30, minRuns: 1, minEventWaits: 1, run: func() error {
			_, err := q.ListJobEventWaits(ctx, db.ListJobEventWaitsParams{NamespaceID: nsB, JobID: jobB, OpenOnly: true, RowLimit: 51})
			return err
		}},
		// About 3,300 of plan-a's runs in the last 30 days failed: only those are read.
		{name: "GetFailureStats all jobs 30d", maxRuns: 4000, minRuns: 1000, run: func() error {
			_, err := q.GetFailureStats(ctx, db.GetFailureStatsParams{Tz: "Europe/Paris", NamespaceID: nsA, FromTime: now.AddDate(0, 0, -30), ToTime: now.Add(time.Hour)})
			return err
		}},
		// The job has about 250 runs in 90 days.
		{name: "GetFailureStats one job 90d", maxRuns: 300, minRuns: 10, run: func() error {
			_, err := q.GetFailureStats(ctx, db.GetFailureStatsParams{Tz: "UTC", NamespaceID: nsA, FromTime: now.AddDate(0, 0, -90), ToTime: now.Add(time.Hour), JobID: &oneJob})
			return err
		}},
	}
	for _, tc := range planCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); err != nil {
				t.Fatalf("run: %v", err)
			}
			root, pretty := explainAnalyze(ctx, t, pool, tap)
			if scans := seqScans(root, "runs", "task_runs", "job_events", "event_waits"); len(scans) > 0 {
				t.Errorf("Seq Scan on %v\n%s", scans, pretty)
			}
			for table, maxRows := range map[string]float64{"runs": tc.maxRuns, "task_runs": tc.maxTaskRuns, "job_events": tc.maxJobEvents, "event_waits": tc.maxEventWaits} {
				n := rowsExamined(root, table)
				t.Logf("%s: examined %v rows of %s (limit %v)", tc.name, n, table, maxRows)
				if minRows := map[string]float64{"runs": tc.minRuns, "event_waits": tc.minEventWaits}[table]; n < minRows {
					t.Errorf("plan examined %v rows of %s, want at least %v (the case is vacuous)\n%s", n, table, minRows, pretty)
				}
				if n > maxRows {
					t.Errorf("plan examined %v rows of %s, want at most %v\n%s", n, table, maxRows, pretty)
				}
			}
		})
	}
	// The classifier's claim, one namespace at a time, in its normal state:
	// every failed run but the 5 newest of each namespace has a class. It reads
	// failed runs of the namespace only, through an index, never a Seq Scan.
	// How many it reads depends on the bounds the classifier passes.
	var nFailedA int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM runs WHERE namespace_id = $1 AND status = 'failed'", nsA).Scan(&nFailedA); err != nil {
		t.Fatal(err)
	}
	endOfTime := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	claimCases := []struct {
		name string
		// prepare runs in the case's transaction and returns the claim's
		// bounds.
		prepare     func(t *testing.T, tx pgx.Tx) db.ClaimUnclassifiedFailedRunsParams
		wantClaimed int
		maxRuns     float64
	}{
		// Steady state: runs settled in the last 3 hours (the classifier uses
		// the start of its last pass minus 10 minutes; the seed's 5 newest
		// failed runs of plan-a are within 3 hours). Reads that window only.
		{name: "steady", wantClaimed: unclassifiedSeeded, maxRuns: 100,
			prepare: func(*testing.T, pgx.Tx) db.ClaimUnclassifiedFailedRunsParams {
				return db.ClaimUnclassifiedFailedRunsParams{NamespaceID: nsA, AfterAt: now.Add(-3 * time.Hour), BeforeAt: endOfTime, BeforeID: uuid.Max, RowLimit: 100}
			}},
		// Backlog drain, cursor deep in the history with every older run
		// unclassified: reads one batch below the cursor.
		{name: "backlog below cursor", wantClaimed: 100, maxRuns: 100,
			prepare: func(t *testing.T, tx pgx.Tx) db.ClaimUnclassifiedFailedRunsParams {
				p := db.ClaimUnclassifiedFailedRunsParams{NamespaceID: nsA, RowLimit: 100}
				if err := tx.QueryRow(ctx, `SELECT COALESCE(finished_at, created_at), id FROM runs
					WHERE namespace_id = $1 AND status = 'failed'
					ORDER BY COALESCE(finished_at, created_at) DESC, id DESC OFFSET 2000 LIMIT 1`, nsA).Scan(&p.BeforeAt, &p.BeforeID); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.Exec(ctx, `DELETE FROM run_failure_classes c USING runs r
					WHERE c.namespace_id = $1 AND r.namespace_id = c.namespace_id AND r.id = c.run_id
					  AND (COALESCE(r.finished_at, r.created_at), r.id) < ($2, $3)`, nsA, p.BeforeAt, p.BeforeID); err != nil {
					t.Fatal(err)
				}
				return p
			}},
		// The first pass after a start, with nothing left to drain: walks the
		// namespace's failed runs once through the index (the anti-join has
		// no shortcut), then the classifier is in the steady state.
		{name: "backlog from the top, mostly classified", wantClaimed: unclassifiedSeeded, maxRuns: float64(nFailedA),
			prepare: func(*testing.T, pgx.Tx) db.ClaimUnclassifiedFailedRunsParams {
				return db.ClaimUnclassifiedFailedRunsParams{NamespaceID: nsA, BeforeAt: endOfTime, BeforeID: uuid.Max, RowLimit: 100}
			}},
	}
	for _, tc := range claimCases {
		t.Run("ClaimUnclassifiedFailedRuns "+tc.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			claimed, err := q.WithTx(tx).ClaimUnclassifiedFailedRuns(ctx, tc.prepare(t, tx))
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if len(claimed) != tc.wantClaimed {
				t.Fatalf("claimed %d runs, want %d", len(claimed), tc.wantClaimed)
			}
			for _, r := range claimed {
				if r.NamespaceID != nsA {
					t.Fatalf("claimed a run of namespace %s", r.NamespaceID)
				}
			}
			root, pretty := explainAnalyze(ctx, t, tx, tap)
			if scans := seqScans(root, "runs", "run_failure_classes"); len(scans) > 0 {
				t.Errorf("Seq Scan on %v\n%s", scans, pretty)
			}
			n := rowsExamined(root, "runs")
			t.Logf("examined %v rows of runs (%d failed in the namespace, limit %v)", n, nFailedA, tc.maxRuns)
			// Every bound, the keyset included, must be an index condition:
			// as a filter the claim would walk from the top on every pass.
			scans := indexScansOn(root, "runs")
			if len(scans) != 1 || scans[0].IndexName != "runs_failed_settled_idx" ||
				!strings.Contains(scans[0].IndexCond, "ROW(") || !strings.Contains(scans[0].IndexCond, "namespace_id") {
				t.Errorf("claim does not seek runs_failed_settled_idx with its bounds\n%s", pretty)
			}
			if n < float64(tc.wantClaimed) || n > tc.maxRuns {
				t.Errorf("plan examined %v rows of runs, want %d to %v\n%s", n, tc.wantClaimed, tc.maxRuns, pretty)
			}
		})
	}
	// Nothing in the seed waits for an event and no approval waits, the normal
	// state. The query must start from the small waiting side and not walk the
	// newest runs one by one looking for a match.
	for _, flags := range []struct {
		name            string
		approval, event bool
	}{
		{"approval", true, false}, {"event", false, true}, {"both", true, true},
	} {
		t.Run("ListRuns zero waiting "+flags.name, func(t *testing.T) {
			if err := listWaiting(ctx, q, nsA, now, flags.approval, flags.event); err != nil {
				t.Fatalf("run: %v", err)
			}
			root, pretty := explainAnalyze(ctx, t, pool, tap)
			if n := rowsExamined(root, "runs"); n >= 100 {
				t.Errorf("plan examined %v rows of runs, want under 100\n%s", n, pretty)
			}
		})
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); err != nil {
				t.Fatalf("run: %v", err)
			}
			root, pretty, _ := explain(ctx, t, pool, tap)
			if tc.selected {
				if scans := seqScans(root, "runs", "task_runs"); len(scans) > 0 {
					t.Errorf("Seq Scan on %v\n%s", scans, pretty)
				}
				return
			}
			t.Log(pretty)
			start := time.Now()
			if err := tc.run(); err != nil {
				t.Fatalf("rerun: %v", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("took %v, want under 2s", d)
			}
		})
	}
}

func listWaiting(ctx context.Context, q *db.Queries, ns uuid.UUID, now time.Time, approval, event bool) error {
	_, err := q.ListWaitingRuns(ctx, db.ListWaitingRunsParams{
		NamespaceID: ns, Statuses: []string{}, Triggers: []string{}, WaitingForApproval: approval, WaitingForEvent: event,
		CursorCreatedAt: now, CursorID: uuid.Nil, RowLimit: 11,
	})
	return err
}

// seedJobTabs gives task runs to the selected job ($2) and most other runs, so
// that task_runs is large enough for an index to beat a scan, and event waits
// and events to the selected job and a share of the others, so the plans of
// this PR's queries face data that is not all one job's. Nothing in plan-a
// waits for an event: the ListRuns zero-waiting cases rely on it.
var seedJobTabs = []string{`
INSERT INTO task_runs (namespace_id, run_id, task_id, status, started_at, finished_at, created_at)
SELECT r.namespace_id, r.id, t.task_id, 'succeeded', r.created_at, r.created_at + interval '5 seconds', r.created_at
FROM runs r CROSS JOIN (VALUES ('extract'), ('transform[0]'), ('transform[1]'), ('load')) t(task_id)
WHERE r.namespace_id = $1 AND (r.job_id = $2 OR right(r.workflow_id, 1) <> '9')`, `
INSERT INTO job_events (namespace_id, job_id, name, received_at, body, source)
SELECT r.namespace_id, r.job_id, (ARRAY['close', 'open', 'sync'])[abs(hashtext(r.id::text)) % 3 + 1], r.created_at, '{"n": 1}', 'api'
FROM runs r WHERE r.namespace_id = $1 AND (r.job_id = $2 OR right(r.workflow_id, 1) = '3')`, `
INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status)
SELECT r.namespace_id, r.id, 'wait', r.job_id, 'close', r.created_at, r.created_at, r.created_at + interval '1 day',
       'timed_out'
FROM runs r WHERE r.namespace_id = $1 AND (r.job_id = $2 OR right(r.workflow_id, 1) = '4')`}

// unclassifiedSeeded is how many failed runs of each namespace
// seedFailureClasses leaves without a class.
const unclassifiedSeeded = 5

// seedFailureClasses classifies every failed run but the 5 newest of each
// namespace, the classifier's normal state: it keeps up, so only fresh
// failures wait.
const seedFailureClasses = `
INSERT INTO run_failure_classes (namespace_id, run_id, failure_class, task_id)
SELECT namespace_id, id, 6, ''
FROM (
    SELECT namespace_id, id,
        row_number() OVER (PARTITION BY namespace_id ORDER BY COALESCE(finished_at, created_at) DESC, id DESC) AS rn
    FROM runs WHERE status = 'failed'
) f
WHERE rn > 5`

// recentRunIDs returns the IDs of a job's newest runs.
func recentRunIDs(ctx context.Context, pool *pgxpool.Pool, ns, job uuid.UUID, n int) ([]uuid.UUID, error) {
	rows, err := pool.Query(ctx, "SELECT id FROM runs WHERE namespace_id = $1 AND job_id = $2 ORDER BY created_at DESC, id DESC LIMIT $3", ns, job, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// seedOpenWaits gives one job of plan-b ($2, in namespace $1) event waits on
// all its runs, 12 of them waiting on live runs. It lives in its own namespace
// so plan-a stays free of waiting event waits.
var seedOpenWaits = []string{`
UPDATE runs SET status = 'running', started_at = NULL, finished_at = NULL
WHERE id IN (SELECT id FROM runs WHERE namespace_id = $1 AND job_id = $2 ORDER BY created_at DESC LIMIT 12)`, `
INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status)
SELECT r.namespace_id, r.id, 'wait', r.job_id, 'close', r.created_at, r.created_at, r.created_at + interval '1 day',
       CASE WHEN r.status = 'running' THEN 'waiting' ELSE 'timed_out' END
FROM runs r WHERE r.namespace_id = $1 AND r.job_id = $2`}
