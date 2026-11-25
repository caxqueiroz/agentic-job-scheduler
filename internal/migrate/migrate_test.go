package migrate_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/migrate"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

var tables = []string{
	"namespaces", "api_tokens", "jobs", "job_versions", "runs", "task_runs", "task_logs",
	"job_schedules", "job_webhooks", "approvals", "calendars", "calendar_holidays",
}

func tableExists(ctx context.Context, t *testing.T, conn *pgx.Conn, name string) bool {
	t.Helper()
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.' || $1) IS NOT NULL", name).Scan(&ok); err != nil {
		t.Fatalf("check table %s: %v", name, err)
	}
	return ok
}

func TestMigrationsUpDownUp(t *testing.T) {
	ctx := context.Background()
	u := testdb.NewEmpty(t)

	v, err := migrate.Up(ctx, u)
	if err != nil {
		t.Fatalf("up: %v", err)
	}
	if v < 60 || v > 69 {
		t.Fatalf("schema version = %d, want within the 00060-00069 range (the highest ticket's)", v)
	}

	conn, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	for _, tbl := range tables {
		if !tableExists(ctx, t, conn, tbl) {
			t.Errorf("after up: table %s missing", tbl)
		}
	}

	if err := migrate.DownTo(ctx, u, 0); err != nil {
		t.Fatalf("down: %v", err)
	}
	for _, tbl := range tables {
		if tableExists(ctx, t, conn, tbl) {
			t.Errorf("after down: table %s still exists", tbl)
		}
	}
	var fn bool
	if err := conn.QueryRow(ctx, "SELECT to_regproc('job_versions_immutable') IS NOT NULL").Scan(&fn); err != nil {
		t.Fatalf("check function: %v", err)
	}
	if fn {
		t.Error("after down: function job_versions_immutable still exists")
	}

	if _, err := migrate.Up(ctx, u); err != nil {
		t.Fatalf("up again: %v", err)
	}
	for _, tbl := range tables {
		if !tableExists(ctx, t, conn, tbl) {
			t.Errorf("after up again: table %s missing", tbl)
		}
	}
}

// fixture inserts two namespaces, each with one job, one version and one run.
type fixture struct {
	ns, job, version, run [2]uuid.UUID
}

func newFixture(ctx context.Context, t *testing.T, conn *pgx.Conn) fixture {
	t.Helper()
	var f fixture
	for i, name := range []string{"team-a", "team-b"} {
		mustScan(ctx, t, conn, &f.ns[i], "INSERT INTO namespaces (name) VALUES ($1) RETURNING id", name)
		mustScan(ctx, t, conn, &f.job[i], "INSERT INTO jobs (namespace_id, name) VALUES ($1, 'job') RETURNING id", f.ns[i])
		mustScan(ctx, t, conn, &f.version[i],
			`INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest)
			 VALUES ($1, $2, 1, '{}', 'image:1', $3) RETURNING id`, f.ns[i], f.job[i], digest("{}"))
		f.run[i] = uuid.New()
		mustExec(ctx, t, conn,
			`INSERT INTO runs (id, namespace_id, job_id, job_version_id, workflow_id) VALUES ($1, $2, $3, $4, $5)`,
			f.run[i], f.ns[i], f.job[i], f.version[i], "run-"+f.run[i].String())
	}
	return f
}

func digest(s string) []byte {
	d := sha256.Sum256([]byte(s))
	return d[:]
}

func mustScan(ctx context.Context, t *testing.T, conn *pgx.Conn, dst *uuid.UUID, sql string, args ...any) {
	t.Helper()
	if err := conn.QueryRow(ctx, sql, args...).Scan(dst); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func mustExec(ctx context.Context, t *testing.T, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestConstraints(t *testing.T) {
	ctx := context.Background()
	u := testdb.New(t)
	conn, err := pgx.Connect(ctx, u)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	f := newFixture(ctx, t, conn)

	// A second job in namespace A, to test a run pointing at another job's version.
	var jobA2 uuid.UUID
	mustScan(ctx, t, conn, &jobA2, "INSERT INTO jobs (namespace_id, name) VALUES ($1, 'job2') RETURNING id", f.ns[0])

	// A calendar in namespace B, to test a holiday pointing at it from A.
	var calB uuid.UUID
	mustScan(ctx, t, conn, &calB, "INSERT INTO calendars (namespace_id, name) VALUES ($1, 'br') RETURNING id", f.ns[1])

	tests := []struct {
		name     string
		sql      string
		args     []any
		wantCode string
	}{
		{
			name:     "calendar whose every day is a weekend day",
			sql:      `INSERT INTO calendars (namespace_id, name, weekend_days) VALUES ($1, 'all', '{1,2,3,4,5,6,7}')`,
			args:     []any{f.ns[0]},
			wantCode: "23514",
		},
		{
			name:     "calendar with weekday 0",
			sql:      `INSERT INTO calendars (namespace_id, name, weekend_days) VALUES ($1, 'zero', '{0}')`,
			args:     []any{f.ns[0]},
			wantCode: "23514",
		},
		{
			name:     "calendar with an upper-case name",
			sql:      `INSERT INTO calendars (namespace_id, name) VALUES ($1, 'BR')`,
			args:     []any{f.ns[0]},
			wantCode: "23514",
		},
		{
			name:     "holiday with a calendar of another namespace",
			sql:      `INSERT INTO calendar_holidays (namespace_id, calendar_id, date, name) VALUES ($1, $2, '2026-12-25', 'Synthetic Day')`,
			args:     []any{f.ns[0], calB},
			wantCode: "23503",
		},
		{
			name: "schedule with cron and a business day",
			sql: `INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap, business_day_n, business_day_at)
			      VALUES ($1, $2, $3, 's1', '0 5 * * *', 'UTC', 'skip', 1, '10:00')`,
			args:     []any{f.ns[0], f.job[0], f.version[0]},
			wantCode: "23514",
		},
		{
			name: "schedule with neither cron nor business day",
			sql: `INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap)
			      VALUES ($1, $2, $3, 's2', '', 'UTC', 'skip')`,
			args:     []any{f.ns[0], f.job[0], f.version[0]},
			wantCode: "23514",
		},
		{
			name: "schedule with business day at 24:00",
			sql: `INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap, business_day_n, business_day_at)
			      VALUES ($1, $2, $3, 's3', '', 'UTC', 'skip', 1, '24:00')`,
			args:     []any{f.ns[0], f.job[0], f.version[0]},
			wantCode: "23514",
		},
		{
			name: "schedule with a calendar of another namespace",
			sql: `INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap, calendar_id)
			      VALUES ($1, $2, $3, 's4', '0 5 * * *', 'UTC', 'skip', $4)`,
			args:     []any{f.ns[0], f.job[0], f.version[0], calB},
			wantCode: "23503",
		},
		{
			name: "job version with a job of another namespace",
			sql: `INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest)
			      VALUES ($1, $2, 2, '{}', 'image:2', $3)`,
			args:     []any{f.ns[0], f.job[1], digest("{}")},
			wantCode: "23503", // foreign_key_violation
		},
		{
			name:     "run with a job version of another namespace",
			sql:      `INSERT INTO runs (id, namespace_id, job_id, job_version_id, workflow_id) VALUES ($1, $2, $3, $4, $5)`,
			args:     []any{uuid.New(), f.ns[0], f.job[0], f.version[1], "run-x1"},
			wantCode: "23503",
		},
		{
			name:     "run with a job version of another job",
			sql:      `INSERT INTO runs (id, namespace_id, job_id, job_version_id, workflow_id) VALUES ($1, $2, $3, $4, $5)`,
			args:     []any{uuid.New(), f.ns[0], jobA2, f.version[0], "run-x2"},
			wantCode: "23503",
		},
		{
			name:     "task run with a run of another namespace",
			sql:      `INSERT INTO task_runs (namespace_id, run_id, task_id, status) VALUES ($1, $2, 't', 'running')`,
			args:     []any{f.ns[0], f.run[1]},
			wantCode: "23503",
		},
		{
			name:     "update a job version",
			sql:      `UPDATE job_versions SET code_ref = 'image:evil' WHERE id = $1`,
			args:     []any{f.version[0]},
			wantCode: "23001", // restrict_violation
		},
		{
			name:     "delete a job version",
			sql:      `DELETE FROM job_versions WHERE id = $1`,
			args:     []any{f.version[0]},
			wantCode: "23001",
		},
		{
			name:     "token with an unknown scope",
			sql:      `INSERT INTO api_tokens (namespace_id, name, token_hash, scopes) VALUES ($1, 't', $2, '{read,root}')`,
			args:     []any{f.ns[0], digest("x")},
			wantCode: "23514", // check_violation
		},
		{
			name:     "token without scopes",
			sql:      `INSERT INTO api_tokens (namespace_id, name, token_hash, scopes) VALUES ($1, 't', $2, '{}')`,
			args:     []any{f.ns[0], digest("y")},
			wantCode: "23514",
		},
		{
			name:     "duplicate job version number",
			sql:      `INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest) VALUES ($1, $2, 1, '{}', 'i', $3)`,
			args:     []any{f.ns[0], f.job[0], digest("{}")},
			wantCode: "23505", // unique_violation
		},
		{
			name:     "unknown run status",
			sql:      `UPDATE runs SET status = 'exploded' WHERE id = $1`,
			args:     []any{f.run[0]},
			wantCode: "23514",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := conn.Exec(ctx, tt.sql, tt.args...)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) {
				t.Fatalf("err = %v, want a Postgres error %s", err, tt.wantCode)
			}
			if pgErr.Code != tt.wantCode {
				t.Fatalf("code = %s (%s), want %s", pgErr.Code, pgErr.Message, tt.wantCode)
			}
		})
	}
}
