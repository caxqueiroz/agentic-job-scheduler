package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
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
	// Batch is how many failed runs one pass classifies per namespace.
	// Default 100.
	Batch int
	// Margin is how far before the start of its last complete pass the
	// drained classifier still looks for new failures, for runs whose
	// finished_at is written late or by a clock a little behind. Default 10m.
	Margin time.Duration
}

// endOfTime and uuid.Max make the "no bound" keyset of the claim.
var endOfTime = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// FailureClassifier stores the cause of each failed run in
// run_failure_classes so the Insights page and the runs failure-cause filter
// read it instead of rebuilding every explanation. It uses explain.Failure
// only, never a language model, and logs run ids and counts only.
//
// It works one namespace at a time. After it starts it drains each
// namespace's backlog, newest first, with a keyset cursor kept in memory, so
// each pass reads about one batch of runs. Once a drain pass comes back
// short without errors the namespace is drained, and from then on a pass
// reads only runs settled since the start of the last complete pass (or of
// the drain) minus Margin. A failed run that is old and still unclassified
// after the drain, which only happens when its finished_at is written more
// than Margin late, waits for the next start, which drains again: the drain
// reads the namespace's classified failed runs once through an index.
type FailureClassifier struct {
	pool   *pgxpool.Pool
	h      *handlers
	logger *slog.Logger
	cfg    FailureClassifierConfig

	mu      sync.Mutex // one pass at a time; guards cursors
	cursors map[uuid.UUID]*claimCursor
}

// claimCursor is where one namespace's claim stands.
type claimCursor struct {
	// drained is set once a drain pass came back short with no errors.
	drained bool
	// While draining, the claim takes runs strictly before this keyset.
	beforeAt time.Time
	beforeID uuid.UUID
	// drainStart is when the namespace's first drain pass began.
	drainStart time.Time
	// Once drained, the claim takes runs settled after since.
	since time.Time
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
	if cfg.Margin <= 0 {
		cfg.Margin = 10 * time.Minute
	}
	return &FailureClassifier{pool: pool, h: h, logger: logger, cfg: cfg, cursors: map[uuid.UUID]*claimCursor{}}
}

// Run classifies at start and every Interval until ctx ends. A pass that
// filled a batch in some namespace and had no error is followed at once by
// the next one, so a backlog drains without waiting for the ticker; a pass
// with an error waits, so a failing run is not retried in a tight loop.
// Errors are logged and the loop goes on.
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

// pass runs once and reports whether another pass should follow at once.
func (c *FailureClassifier) pass(ctx context.Context) bool {
	n, more, err := c.runOnce(ctx)
	if n > 0 {
		c.logger.InfoContext(ctx, "failed runs classified", "count", n)
	}
	if err != nil {
		if ctx.Err() == nil {
			c.logger.WarnContext(ctx, "failure classifier pass failed", "reason", reasonOf(err), "error_type", errorType(err))
		}
		return false
	}
	return more
}

// RunOnce classifies one batch of failed runs with no stored cause in each
// namespace and returns how many it stored.
//
// A run whose stored data cannot be explained is stored as unspecified, so
// it is not tried again on every pass. A database error while gathering a
// run's input stores nothing for that run, which is tried again on the next
// pass; the pass goes on with the runs after it and then returns an error.
// An error in one namespace does not stop the others. Logs and errors hold
// namespace and run ids, fixed reasons and error types only, never an
// error's text, which can quote stored run data.
func (c *FailureClassifier) RunOnce(ctx context.Context) (int, error) {
	n, _, err := c.runOnce(ctx)
	return n, err
}

// runOnce is RunOnce that also reports whether some namespace filled a
// batch with no error anywhere, so more may be waiting.
func (c *FailureClassifier) runOnce(ctx context.Context) (stored int, more bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	nsIDs, err := c.h.q.ListNamespaceIDs(ctx)
	if err != nil {
		return 0, false, &passError{reason: "list namespaces failed", err: err}
	}
	var errs []error
	for _, nsID := range nsIDs {
		n, full, err := c.classifyNamespace(ctx, nsID)
		stored += n
		if err != nil {
			if ctx.Err() != nil {
				return stored, false, ctx.Err()
			}
			errs = append(errs, err)
			continue
		}
		more = more || full
	}
	switch len(errs) {
	case 0:
	case 1:
		return stored, false, errs[0]
	default:
		return stored, false, errors.Join(errs...)
	}
	return stored, more, nil
}

// classifyNamespace claims and classifies one batch of a namespace's failed
// runs and moves its cursor. It reports how many it stored and whether the
// batch was full. The claim and the inserts share a transaction, so
// replicas skip runs another one is classifying; the inputs are read through
// the pool, so a failed read does not abort the transaction.
func (c *FailureClassifier) classifyNamespace(ctx context.Context, nsID uuid.UUID) (stored int, full bool, err error) {
	passStart := time.Now()
	cur := c.cursors[nsID]
	if cur == nil {
		cur = &claimCursor{beforeAt: endOfTime, beforeID: uuid.Max, drainStart: passStart}
		c.cursors[nsID] = cur
	}
	params := db.ClaimUnclassifiedFailedRunsParams{
		NamespaceID: nsID, BeforeAt: endOfTime, BeforeID: uuid.Max, RowLimit: int32(c.cfg.Batch),
	}
	if cur.drained {
		params.AfterAt = cur.since
	} else {
		params.BeforeAt, params.BeforeID = cur.beforeAt, cur.beforeID
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return 0, false, &passError{reason: "begin classify failed", err: err}
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	qtx := c.h.q.WithTx(tx)
	claimed, err := qtx.ClaimUnclassifiedFailedRuns(ctx, params)
	if err != nil {
		return 0, false, &passError{reason: "claim failed runs failed", err: err}
	}
	// The drain cursor moves to the last run stored before the first one
	// skipped, so a skipped run is claimed again.
	nextAt, nextID := cur.beforeAt, cur.beforeID
	var skipErr error
	for _, r := range claimed {
		class, task, err := c.classify(ctx, r)
		if err != nil {
			if ctx.Err() != nil {
				// Shutting down: leave the batch for the next pass.
				return 0, false, ctx.Err()
			}
			var ie *inputError
			if !errors.As(err, &ie) || !ie.broken {
				c.logger.WarnContext(ctx, "failure classifier skipped a run on a database error",
					"namespace_id", nsID.String(), "run_id", r.ID.String(), "reason", reasonOf(err), "error_type", errorType(err))
				if skipErr == nil {
					skipErr = err
				}
				continue
			}
			c.logger.WarnContext(ctx, "failed run cannot be explained, stored as unspecified",
				"run_id", r.ID.String(), "reason", ie.msg, "error_type", errorType(err))
		}
		n, err := qtx.InsertFailureClass(ctx, db.InsertFailureClassParams{
			NamespaceID: r.NamespaceID, RunID: r.ID, FailureClass: int16(class), TaskID: task,
		})
		if err != nil {
			return 0, false, &passError{reason: "store failure class failed", err: err}
		}
		stored += int(n)
		if skipErr == nil {
			nextAt, nextID = r.SettledAt, r.ID
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, false, &passError{reason: "commit classify failed", err: err}
	}

	short := len(claimed) < c.cfg.Batch
	switch {
	case !cur.drained:
		cur.beforeAt, cur.beforeID = nextAt, nextID
		if short && skipErr == nil {
			// Everything before the drain's start is done; what settled
			// since is the steady state's.
			cur.drained, cur.since = true, cur.drainStart.Add(-c.cfg.Margin)
		}
	case short && skipErr == nil:
		cur.since = passStart.Add(-c.cfg.Margin)
	}
	if skipErr != nil {
		return stored, false, &passError{reason: "database error while classifying a run", err: skipErr}
	}
	return stored, !short, nil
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
	row, err := c.h.q.GetRun(ctx, db.GetRunParams{NamespaceID: r.NamespaceID, ID: r.ID})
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
