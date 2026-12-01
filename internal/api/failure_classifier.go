package api

import (
	"context"
	"errors"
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
	if n > 0 {
		c.logger.InfoContext(ctx, "failed runs classified", "count", n)
	}
	if err != nil {
		if ctx.Err() == nil {
			c.logger.WarnContext(ctx, "failure classifier pass failed", "reason", reasonOf(err), "error_type", errorType(err))
		}
		return false
	}
	return n >= c.cfg.Batch
}

// RunOnce classifies one batch of failed runs that have no stored cause and
// returns how many it stored. The claim and the inserts share a transaction,
// so replicas skip runs another one is classifying.
//
// A run whose stored data cannot be explained is stored as unspecified, so
// it is not tried again on every pass. A database error while gathering a
// run's input stores nothing for that run and ends the pass with an error,
// keeping the runs stored before it; the run is tried again on the next
// pass. Logs and errors hold run ids, fixed reasons and error types only,
// never an error's text, which can quote stored run data.
func (c *FailureClassifier) RunOnce(ctx context.Context) (int, error) {
	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return 0, &passError{reason: "begin classify failed", err: err}
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	qtx := c.h.q.WithTx(tx)
	claimed, err := qtx.ClaimUnclassifiedFailedRuns(ctx, int32(c.cfg.Batch))
	if err != nil {
		return 0, &passError{reason: "claim failed runs failed", err: err}
	}
	stored := 0
	for _, r := range claimed {
		class, task, err := c.classify(ctx, r)
		if err != nil {
			if ctx.Err() != nil {
				// Shutting down: leave the batch for the next pass.
				return 0, ctx.Err()
			}
			var ie *inputError
			if !errors.As(err, &ie) || !ie.broken {
				c.logger.WarnContext(ctx, "failure classifier skipped a run on a database error",
					"run_id", r.ID.String(), "reason", reasonOf(err), "error_type", errorType(err))
				if err := tx.Commit(ctx); err != nil {
					return 0, &passError{reason: "commit classify failed", err: err}
				}
				return stored, &passError{reason: "database error while classifying a run", err: err}
			}
			c.logger.WarnContext(ctx, "failed run cannot be explained, stored as unspecified",
				"run_id", r.ID.String(), "reason", ie.msg, "error_type", errorType(err))
		}
		n, err := qtx.InsertFailureClass(ctx, db.InsertFailureClassParams{
			NamespaceID: r.NamespaceID, RunID: r.ID, FailureClass: int16(class), TaskID: task,
		})
		if err != nil {
			return 0, &passError{reason: "store failure class failed", err: err}
		}
		stored += int(n)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, &passError{reason: "commit classify failed", err: err}
	}
	return stored, nil
}

// classify returns the run's failure class and failed task. Errors are
// *inputError. A broken one (unreadable stored data, or a panic in the
// explainer) comes with the unspecified class. A job graph that cannot be
// decoded is not an error: the run is classified without it, as
// ExplainFailure does.
func (c *FailureClassifier) classify(ctx context.Context, r db.ClaimUnclassifiedFailedRunsRow) (class ajsv1.FailureClass, task string, err error) {
	defer func() {
		if p := recover(); p != nil {
			class, task = ajsv1.FailureClass_FAILURE_CLASS_UNSPECIFIED, ""
			err = &inputError{msg: "explain failure panicked", broken: true, err: fmt.Errorf("panic: %v", p)}
		}
	}()
	row, err := c.h.q.GetRun(ctx, db.GetRunParams(r))
	if err != nil {
		return 0, "", &inputError{msg: "get run failed", err: err}
	}
	in, graphErr, err := c.h.gatherFailureInput(ctx, r.NamespaceID, fromGetRow(row))
	if err != nil {
		return 0, "", err
	}
	if graphErr != nil {
		var ie *inputError
		if !errors.As(graphErr, &ie) || !ie.broken {
			return 0, "", graphErr
		}
		c.logger.InfoContext(ctx, "failed run classified without its job graph",
			"run_id", r.ID.String(), "reason", ie.msg, "error_type", errorType(graphErr))
	}
	e := explain.Failure(in)
	return e.GetClassification(), e.GetFailedTask().GetTaskId(), nil
}

// passError ends a pass. Its text is a fixed reason, never the cause's text,
// which can quote stored data; Unwrap gives the cause.
type passError struct {
	reason string
	err    error
}

func (e *passError) Error() string { return "failure classifier: " + e.reason }
func (e *passError) Unwrap() error { return e.err }

// reasonOf is the fixed reason of a classifier error, safe to log.
func reasonOf(err error) string {
	var pe *passError
	if errors.As(err, &pe) {
		return pe.reason
	}
	var ie *inputError
	if errors.As(err, &ie) {
		return ie.msg
	}
	return "unknown"
}

// errorType names the innermost error's type, for logs that must not hold
// its text.
func errorType(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return fmt.Sprintf("%T", err)
		}
		err = u
	}
}
