package migrate_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

func TestEventQueries(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	f := newFixture(ctx, t, conn)
	q := db.New(conn)

	insert := func(ns, job uuid.UUID, name, body string, at time.Time) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		mustScan(ctx, t, conn, &id,
			`INSERT INTO job_events (namespace_id, job_id, name, received_at, body, source) VALUES ($1, $2, $3, $4, $5::jsonb, 'api') RETURNING id`,
			ns, job, name, at, body)
		return id
	}
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	insert(f.ns[0], f.job[0], "close", `{"n":1}`, base)
	newest := insert(f.ns[0], f.job[0], "close", `"newest"`, base.Add(2*time.Hour))
	insert(f.ns[0], f.job[0], "close", `{"n":2}`, base.Add(time.Hour))
	insert(f.ns[0], f.job[0], "other", `{"n":9}`, base.Add(3*time.Hour))

	t.Run("InsertJobEvent returns the id and time", func(t *testing.T) {
		got, err := q.InsertJobEvent(ctx, db.InsertJobEventParams{
			NamespaceID: f.ns[0], JobID: f.job[0], Name: "ins", Body: []byte(`null`), Source: "webhook",
		})
		if err != nil {
			t.Fatalf("InsertJobEvent: %v", err)
		}
		if got.ID == uuid.Nil || got.ReceivedAt.IsZero() {
			t.Fatalf("got %+v, want an id and a time", got)
		}
	})

	tests := []struct {
		name    string
		ns      uuid.UUID
		run     uuid.UUID
		event   string
		since   time.Time
		want    uuid.UUID
		wantNon bool
	}{
		{name: "newest of three", ns: f.ns[0], run: f.run[0], event: "close", since: base.Add(-time.Hour), want: newest},
		{name: "since after all of them", ns: f.ns[0], run: f.run[0], event: "close", since: base.Add(3 * time.Hour), wantNon: true},
		{name: "since equal to the newest counts", ns: f.ns[0], run: f.run[0], event: "close", since: base.Add(2 * time.Hour), want: newest},
		{name: "other namespace sees nothing", ns: f.ns[1], run: f.run[0], event: "close", since: base.Add(-time.Hour), wantNon: true},
		{name: "other job sees nothing", ns: f.ns[1], run: f.run[1], event: "close", since: base.Add(-time.Hour), wantNon: true},
	}
	for _, tt := range tests {
		t.Run("FindJobEvent "+tt.name, func(t *testing.T) {
			got, err := q.FindJobEvent(ctx, db.FindJobEventParams{NamespaceID: tt.ns, RunID: tt.run, Name: tt.event, Since: tt.since})
			if tt.wantNon {
				if !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("err = %v, want no rows", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("FindJobEvent: %v", err)
			}
			if got.ID != tt.want {
				t.Fatalf("id = %v, want %v", got.ID, tt.want)
			}
		})
	}

	wait := func(ns, run uuid.UUID, task, status string) db.UpsertEventWaitParams {
		return db.UpsertEventWaitParams{
			NamespaceID: ns, RunID: run, TaskID: task, Name: "close", Since: base, StartedAt: base,
			Deadline: base.Add(10 * time.Hour), Status: status,
		}
	}

	t.Run("UpsertEventWait takes the job from the run and ignores another namespace", func(t *testing.T) {
		if err := q.UpsertEventWait(ctx, wait(f.ns[0], f.run[0], "a", "waiting")); err != nil {
			t.Fatalf("UpsertEventWait: %v", err)
		}
		if err := q.UpsertEventWait(ctx, wait(f.ns[0], f.run[1], "x", "waiting")); err != nil {
			t.Fatalf("UpsertEventWait other namespace: %v", err)
		}
		waits, err := q.ListEventWaits(ctx, db.ListEventWaitsParams{NamespaceID: f.ns[0], RunID: f.run[0]})
		if err != nil || len(waits) != 1 || waits[0].JobID != f.job[0] {
			t.Fatalf("waits = %+v, err = %v, want one for job %v", waits, err, f.job[0])
		}
		other, err := q.ListEventWaits(ctx, db.ListEventWaitsParams{NamespaceID: f.ns[0], RunID: f.run[1]})
		if err != nil || len(other) != 0 {
			t.Fatalf("other = %+v, err = %v, want none", other, err)
		}
	})

	t.Run("UpsertEventWait updates only while waiting", func(t *testing.T) {
		w := wait(f.ns[0], f.run[0], "a", "received")
		w.EventID = &newest
		ended := base.Add(time.Hour)
		w.EndedAt = pgtype.Timestamptz{Time: ended, Valid: true}
		if err := q.UpsertEventWait(ctx, w); err != nil {
			t.Fatalf("first: %v", err)
		}
		late := wait(f.ns[0], f.run[0], "a", "timed_out")
		if err := q.UpsertEventWait(ctx, late); err != nil {
			t.Fatalf("second: %v", err)
		}
		waits, err := q.ListEventWaits(ctx, db.ListEventWaitsParams{NamespaceID: f.ns[0], RunID: f.run[0]})
		if err != nil || len(waits) != 1 {
			t.Fatalf("waits = %+v, err = %v", waits, err)
		}
		if waits[0].Status != "received" || waits[0].EventID == nil || *waits[0].EventID != newest {
			t.Fatalf("wait = %+v, want received with the event kept", waits[0])
		}
	})

	t.Run("ListEventWaits is ordered by start, then task", func(t *testing.T) {
		for _, task := range []string{"z", "b"} {
			if err := q.UpsertEventWait(ctx, wait(f.ns[0], f.run[0], task, "waiting")); err != nil {
				t.Fatalf("UpsertEventWait %s: %v", task, err)
			}
		}
		waits, err := q.ListEventWaits(ctx, db.ListEventWaitsParams{NamespaceID: f.ns[0], RunID: f.run[0]})
		if err != nil {
			t.Fatalf("ListEventWaits: %v", err)
		}
		var got []string
		for _, w := range waits {
			got = append(got, w.TaskID)
		}
		if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "z" {
			t.Fatalf("tasks = %v, want [a b z]", got)
		}
	})

	t.Run("ListOpenEventWaits needs a waiting wait on a run that is not finished", func(t *testing.T) {
		list := func(ns, job uuid.UUID) []db.ListOpenEventWaitsRow {
			t.Helper()
			rows, err := q.ListOpenEventWaits(ctx, db.ListOpenEventWaitsParams{NamespaceID: ns, JobID: job, Name: "close"})
			if err != nil {
				t.Fatalf("ListOpenEventWaits: %v", err)
			}
			return rows
		}
		rows := list(f.ns[0], f.job[0])
		if len(rows) != 2 || rows[0].RunID != f.run[0] || rows[0].WorkflowID != "run-"+f.run[0].String() {
			t.Fatalf("rows = %+v, want tasks b and z of run 0", rows)
		}
		if got := list(f.ns[1], f.job[0]); len(got) != 0 {
			t.Fatalf("other namespace rows = %+v, want none", got)
		}
		mustExec(ctx, t, conn, `UPDATE runs SET status = 'succeeded', finished_at = now() WHERE id = $1`, f.run[0])
		if got := list(f.ns[0], f.job[0]); len(got) != 0 {
			t.Fatalf("finished run rows = %+v, want none", got)
		}
	})
}
