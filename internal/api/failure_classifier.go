package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

// FailureClassifierConfig tunes the FailureClassifier. Zero values take the
// defaults.
type FailureClassifierConfig struct {
	// Interval between passes. Default 30s.
	Interval time.Duration
	// Batch is how many failed runs one pass classifies. Default 100.
	Batch int
}

// FailureClassifier stores the cause of each failed run in
// run_failure_classes, newest first, so the Insights page and the runs
// failure-cause filter read it instead of rebuilding every explanation. It
// works through the backlog of old runs the same way. It uses
// explain.Failure only, never a language model, and logs run ids and counts
// only.
type FailureClassifier struct {
	pool   *pgxpool.Pool
	h      *handlers
	logger *slog.Logger
	cfg    FailureClassifierConfig
}

// NewFailureClassifier returns a FailureClassifier that builds failure
// inputs with h.
func NewFailureClassifier(pool *pgxpool.Pool, h *handlers, logger *slog.Logger, cfg FailureClassifierConfig) *FailureClassifier {
	if cfg.Interval <= 0 {
		cfg.Interval = 30 * time.Second
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 100
	}
	return &FailureClassifier{pool: pool, h: h, logger: logger, cfg: cfg}
}

// Run classifies a batch at start and every Interval until ctx ends. A full
// batch is followed at once by the next one, so a backlog drains without
// waiting for the ticker. Errors are logged and the loop goes on.
func (c *FailureClassifier) Run(ctx context.Context) {
	t := time.NewTicker(c.cfg.Interval)
	defer t.Stop()
	for {
		if c.pass(ctx) && ctx.Err() == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pass runs one batch and reports whether it was full.
func (c *FailureClassifier) pass(ctx context.Context) bool {
	n, err := c.RunOnce(ctx)
	if err != nil {
		if ctx.Err() == nil {
			c.logger.WarnContext(ctx, "failure classifier pass failed", "error", err)
		}
		return false
	}
	if n > 0 {
		c.logger.InfoContext(ctx, "failed runs classified", "count", n)
	}
	return n >= c.cfg.Batch
}

// RunOnce classifies one batch of failed runs that have no stored cause and
// returns how many it stored. The claim and the inserts share a transaction,
// so replicas skip runs another one is classifying. A run whose failure
// input cannot be built is logged by id and stored as unspecified, so it is
// not tried again on every pass.
func (c *FailureClassifier) RunOnce(ctx context.Context) (int, error) {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin classify: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	qtx := c.h.q.WithTx(tx)
	claimed, err := qtx.ClaimUnclassifiedFailedRuns(ctx, int32(c.cfg.Batch))
	if err != nil {
		return 0, fmt.Errorf("claim failed runs: %w", err)
	}
	stored := 0
	for _, r := range claimed {
		class, task, err := c.classify(ctx, r)
		if err != nil {
			if ctx.Err() != nil {
				// Shutting down: leave the run for the next pass.
				return 0, ctx.Err()
			}
			c.logger.WarnContext(ctx, "classify failed run failed", "run_id", r.ID.String())
		}
		n, err := qtx.InsertFailureClass(ctx, db.InsertFailureClassParams{
			NamespaceID: r.NamespaceID, RunID: r.ID, FailureClass: int16(class), TaskID: task,
		})
		if err != nil {
			return 0, fmt.Errorf("store failure class: %w", err)
		}
		stored += int(n)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit classify: %w", err)
	}
	return stored, nil
}

// classify returns the run's failure class and failed task. On an error, or
// a panic in the explainer, the class is unspecified.
func (c *FailureClassifier) classify(ctx context.Context, r db.ClaimUnclassifiedFailedRunsRow) (class ajsv1.FailureClass, task string, err error) {
	defer func() {
		if p := recover(); p != nil {
			class, task, err = ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED, "", fmt.Errorf("explain failure panicked: %v", p)
		}
	}()
	row, err := c.h.q.GetRun(ctx, db.GetRunParams(r))
	if err != nil {
		return 0, "", fmt.Errorf("get run: %w", err)
	}
	in, err := c.h.failureInput(ctx, r.NamespaceID, fromGetRow(row))
	if err != nil {
		return 0, "", err
	}
	e := explain.Failure(in)
	return e.GetClassification(), e.GetFailedTask().GetTaskId(), nil
}
