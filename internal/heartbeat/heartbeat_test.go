package heartbeat_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/heartbeat"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

func TestStateOf(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		age  time.Duration
		want heartbeat.State
	}{
		{"fresh", 0, heartbeat.OK},
		{"three intervals", 90 * time.Second, heartbeat.OK},
		{"just over three", 91 * time.Second, heartbeat.Degraded},
		{"ten intervals", 300 * time.Second, heartbeat.Degraded},
		{"just over ten", 301 * time.Second, heartbeat.Down},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := heartbeat.StateOf(now.Add(-tc.age), 30*time.Second, now); got != tc.want {
				t.Errorf("StateOf(age %v) = %v, want %v", tc.age, got, tc.want)
			}
		})
	}
}

func TestBeatUpsertsAndPrunes(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)
	b := heartbeat.New(pool, slog.New(slog.DiscardHandler))

	// A dead replica's row, 2 days old, and one of another component.
	for _, c := range []string{heartbeat.RunReconciler, heartbeat.SlackSender} {
		if _, err := pool.Exec(ctx,
			"INSERT INTO component_heartbeats (component, replica_id, interval_ms, last_ok_at) VALUES ($1, $2, 1000, now() - interval '2 days')",
			c, uuid.New()); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}

	b.Beat(ctx, heartbeat.RunReconciler, 30*time.Second)
	var first time.Time
	if err := pool.QueryRow(ctx, "SELECT last_ok_at FROM component_heartbeats WHERE component = $1", heartbeat.RunReconciler).Scan(&first); err != nil {
		t.Fatalf("one row expected: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	b.Beat(ctx, heartbeat.RunReconciler, 30*time.Second)

	var n int
	var second time.Time
	if err := pool.QueryRow(ctx, "SELECT count(*), max(last_ok_at) FROM component_heartbeats WHERE component = $1", heartbeat.RunReconciler).Scan(&n, &second); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("run_reconciler rows = %d, want 1 (dead replica pruned, own row upserted)", n)
	}
	if !second.After(first) {
		t.Errorf("second beat %v is not after first %v", second, first)
	}

	rows, err := q.ListComponentHeartbeats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range rows {
		got[r.Component] = r.IntervalMs
	}
	if len(rows) != 2 || got[heartbeat.RunReconciler] != 30000 {
		t.Errorf("list = %+v, want one row per component with interval 30000", rows)
	}
	// The slack_sender row was not touched by a run_reconciler beat.
	var other int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM component_heartbeats WHERE component = $1", heartbeat.SlackSender).Scan(&other); err != nil || other != 1 {
		t.Errorf("slack_sender rows = %d (err %v), want 1", other, err)
	}
}

func TestBeatFailureDoesNotPanic(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	heartbeat.New(pool, slog.New(slog.DiscardHandler)).Beat(context.Background(), heartbeat.SlackSender, time.Second)
}
