// Package heartbeat records the last successful pass of the background
// loops, so the health page can tell a stuck loop from a working one.
package heartbeat

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// The components that beat. They match the table's CHECK constraint.
const (
	RunReconciler      = "run_reconciler"
	ScheduleReconciler = "schedule_reconciler"
	SlackSender        = "slack_sender"
)

// State is how fresh a component's newest beat is.
type State int

// The states, from freshest to stalest.
const (
	OK State = iota
	Degraded
	Down
)

func (s State) String() string {
	switch s {
	case OK:
		return "ok"
	case Degraded:
		return "degraded"
	default:
		return "down"
	}
}

// StateOf is OK when the last beat is at most 3 intervals old, Degraded when
// at most 10, and Down otherwise.
func StateOf(lastOK time.Time, interval time.Duration, now time.Time) State {
	age := now.Sub(lastOK)
	switch {
	case age <= 3*interval:
		return OK
	case age <= 10*interval:
		return Degraded
	default:
		return Down
	}
}

// Beater writes this process's beats.
type Beater struct {
	q       *db.Queries
	replica uuid.UUID
	logger  *slog.Logger
}

// New returns a Beater with a replica ID of its own.
func New(pool *pgxpool.Pool, logger *slog.Logger) *Beater {
	return &Beater{q: db.New(pool), replica: uuid.New(), logger: logger}
}

// Beat records a successful pass of component. A failure is logged and
// otherwise ignored: a missed beat must not stop the loop.
func (b *Beater) Beat(ctx context.Context, component string, interval time.Duration) {
	err := b.q.BeatComponent(ctx, db.BeatComponentParams{
		Component: component, ReplicaID: b.replica, IntervalMs: interval.Milliseconds(), LastOkAt: time.Now(),
	})
	if err != nil && ctx.Err() == nil {
		b.logger.WarnContext(ctx, "heartbeat failed", "component", component, "error", err)
	}
}

// OnPass returns the hook a loop calls after each successful pass.
func (b *Beater) OnPass(component string) func(context.Context, time.Duration) {
	return func(ctx context.Context, interval time.Duration) { b.Beat(ctx, component, interval) }
}
