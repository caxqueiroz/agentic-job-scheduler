package runs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// Run statuses stored in the index.
const (
	StatusPending    = "pending"
	StatusRunning    = "running"
	StatusCancelling = "cancelling"
	StatusSucceeded  = "succeeded"
	StatusFailed     = "failed"
	StatusCancelled  = "cancelled"
)

// Run triggers stored in the index (runs.triggered_by).
const (
	TriggerManual   = "manual"
	TriggerSchedule = "schedule"
	TriggerWebhook  = "webhook"
	TriggerAgent    = "agent"
	TriggerAPI      = "api"
)

// IsTerminal reports whether status is final.
func IsTerminal(status string) bool {
	return status == StatusSucceeded || status == StatusFailed || status == StatusCancelled
}

// WorkflowID returns the Temporal workflow ID of a run.
func WorkflowID(runID uuid.UUID) string { return "run-" + runID.String() }

// Errors returned by Service.
var (
	ErrRunNotFound = errors.New("run not found")
	ErrRunFinished = errors.New("run has already finished")
)

// Config tunes the service. Zero values take the defaults.
type Config struct {
	// StartMaxAttempts bounds start attempts for a run whose workflow
	// Temporal does not know about. Default 10.
	StartMaxAttempts int32
	// CancelGrace is how long after the last start attempt a cancelled run
	// with no visible workflow is marked cancelled. Default 5 minutes.
	CancelGrace time.Duration
	// MinAge is how long a pending or cancelling run is left alone before the
	// reconciler checks it, and the lease between checks. Default 30s.
	MinAge time.Duration
	// BatchSize is the number of runs claimed per namespace and pass. Default 100.
	BatchSize int32
	// Now returns the current time (tests). Default time.Now.
	Now func() time.Time
	// OnPass, when set, is called by RunReconciler after each pass that
	// returned no error, with the loop's interval.
	OnPass func(ctx context.Context, interval time.Duration)
}

func (c Config) withDefaults() Config {
	if c.StartMaxAttempts <= 0 {
		c.StartMaxAttempts = 10
	}
	if c.CancelGrace <= 0 {
		c.CancelGrace = 5 * time.Minute
	}
	if c.MinAge <= 0 {
		c.MinAge = 30 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// Service starts, cancels and reconciles runs. Every status write is
// conditional on the current status, so the API never overwrites a terminal
// status written by the orchestrator.
type Service struct {
	q        db.Querier
	events   EventStore
	launcher Launcher
	logger   *slog.Logger
	cfg      Config

	starts    metric.Int64Counter
	reconcile metric.Int64Counter
}

// NewService returns a Service.
func NewService(q db.Querier, l Launcher, logger *slog.Logger, cfg Config) *Service {
	meter := otel.Meter("github.com/caxqueiroz/agentic-job-scheduler/internal/runs")
	starts, _ := meter.Int64Counter("ajs.run.starts",
		metric.WithDescription("Workflow start attempts by outcome (accepted, rejected, ambiguous)."))
	reconcile, _ := meter.Int64Counter("ajs.run.reconcile.actions",
		metric.WithDescription("Reconciler actions by kind."))
	return &Service{q: q, events: q, launcher: l, logger: logger, cfg: cfg.withDefaults(), starts: starts, reconcile: reconcile}
}

// Launch starts the workflow of a pending run and records the outcome. It
// returns an error wrapping ErrRejected when Temporal refused the start (the
// run is then failed). An ambiguous outcome is not an error: the run stays
// pending and the reconciler resolves it.
func (s *Service) Launch(ctx context.Context, nsID, runID, versionID uuid.UUID) error {
	// A scheduled run is never pending and never matched here: Temporal
	// started it, so starting it again would duplicate it.
	att, err := s.q.RecordStartAttempt(ctx, db.RecordStartAttemptParams{NamespaceID: nsID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // no longer pending (or not ours to start): nothing to start
	}
	if err != nil {
		return fmt.Errorf("record start attempt: %w", err)
	}
	attempts, wf := att.StartAttempts, att.WorkflowID
	res, err := s.launcher.Start(ctx, StartParams{WorkflowID: wf, NamespaceID: nsID, RunID: runID, JobVersionID: versionID})
	switch {
	case err == nil, errors.Is(err, ErrAlreadyStarted):
		s.count(ctx, s.starts, "accepted")
		return s.markStarted(ctx, nsID, runID, res.TemporalRunID)
	case errors.Is(err, ErrRejected):
		s.count(ctx, s.starts, "rejected")
		s.logger.WarnContext(ctx, "workflow start rejected", "namespace_id", nsID.String(), "run_id", runID.String(), "error", err)
		if _, ferr := s.q.MarkRunStartFailed(ctx, db.MarkRunStartFailedParams{
			NamespaceID: nsID, ID: runID, Error: "workflow start rejected by Temporal",
		}); ferr != nil {
			return fmt.Errorf("mark run failed: %w", ferr)
		}
		return err
	}

	// Unknown outcome: Temporal may have accepted the start before the error.
	s.count(ctx, s.starts, "ambiguous")
	s.logger.WarnContext(ctx, "workflow start outcome unknown",
		"namespace_id", nsID.String(), "run_id", runID.String(), "attempt", attempts, "error", err)
	info, derr := s.launcher.Describe(ctx, wf)
	if derr == nil {
		return s.markStarted(ctx, nsID, runID, info.TemporalRunID)
	}
	// Leave the run pending; the reconciler checks again.
	return nil
}

func (s *Service) markStarted(ctx context.Context, nsID, runID uuid.UUID, temporalRunID string) error {
	if _, err := s.q.MarkRunStarted(ctx, db.MarkRunStartedParams{
		NamespaceID: nsID, ID: runID, TemporalRunID: temporalRunID,
	}); err != nil {
		return fmt.Errorf("mark run started: %w", err)
	}
	return nil
}

// Cancel records a cancel request and asks Temporal to cancel the
// workflow. The run moves to cancelling; the orchestrator writes cancelled.
func (s *Service) Cancel(ctx context.Context, nsID, runID uuid.UUID) error {
	run, err := s.q.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrRunNotFound
	}
	if err != nil {
		return fmt.Errorf("get run: %w", err)
	}
	if _, err := s.q.RequestRunCancel(ctx, db.RequestRunCancelParams{NamespaceID: nsID, ID: runID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRunFinished
		}
		return fmt.Errorf("request cancel: %w", err)
	}
	if err := s.launcher.Cancel(ctx, run.WorkflowID); err != nil {
		// Not found or unknown: the run stays cancelling and the reconciler
		// decides. A single NotFound never means cancelled.
		s.logger.WarnContext(ctx, "workflow cancel not confirmed",
			"namespace_id", nsID.String(), "run_id", runID.String(), "error", err)
	}
	return nil
}

// ReconcileOnce checks pending and cancelling runs in every namespace once.
// It returns the number of runs checked.
func (s *Service) ReconcileOnce(ctx context.Context) (int, error) {
	nsIDs, err := s.q.ListNamespaceIDs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list namespaces: %w", err)
	}
	checked := 0
	for _, nsID := range nsIDs {
		claimed, err := s.q.ClaimRunsToReconcile(ctx, db.ClaimRunsToReconcileParams{
			NamespaceID:   nsID,
			CheckedBefore: s.cfg.Now().Add(-s.cfg.MinAge),
			RowLimit:      s.cfg.BatchSize,
		})
		if err != nil {
			return checked, fmt.Errorf("claim runs: %w", err)
		}
		for _, r := range claimed {
			checked++
			if err := s.reconcileRun(ctx, r); err != nil {
				s.logger.WarnContext(ctx, "reconcile run failed",
					"namespace_id", nsID.String(), "run_id", r.ID.String(), "error", err)
			}
		}
	}
	return checked, nil
}

func (s *Service) reconcileRun(ctx context.Context, r db.Run) error {
	info, err := s.launcher.Describe(ctx, r.WorkflowID)
	found := err == nil
	notFound := errors.Is(err, ErrNotFound)
	if !found && !notFound {
		s.count(ctx, s.reconcile, "describe_failed")
		return fmt.Errorf("describe: %w", err)
	}

	switch r.Status {
	case StatusPending:
		if found {
			s.count(ctx, s.reconcile, "confirmed_start")
			return s.markStarted(ctx, r.NamespaceID, r.ID, info.TemporalRunID)
		}
		if r.StartAttempts >= s.cfg.StartMaxAttempts {
			s.count(ctx, s.reconcile, "start_abandoned")
			_, err := s.q.MarkRunStartFailed(ctx, db.MarkRunStartFailedParams{
				NamespaceID: r.NamespaceID, ID: r.ID,
				Error: fmt.Sprintf("workflow start not confirmed after %d attempts", r.StartAttempts),
			})
			if err != nil {
				return fmt.Errorf("mark run failed: %w", err)
			}
			return nil
		}
		s.count(ctx, s.reconcile, "restart")
		err := s.Launch(ctx, r.NamespaceID, r.ID, r.JobVersionID)
		if err != nil && !errors.Is(err, ErrRejected) {
			return err
		}
		return nil

	case StatusCancelling:
		if found {
			// Record the run ID so the run is known to have started.
			if err := s.markStarted(ctx, r.NamespaceID, r.ID, info.TemporalRunID); err != nil {
				return err
			}
			if info.Running {
				s.count(ctx, s.reconcile, "recancel")
				if err := s.launcher.Cancel(ctx, r.WorkflowID); err != nil && !errors.Is(err, ErrNotFound) {
					return fmt.Errorf("cancel: %w", err)
				}
			}
			// A closed workflow is left to the orchestrator's index update.
			return nil
		}
		if r.TemporalRunID.Valid {
			return nil // it did start; Temporal will report the outcome
		}
		last := r.CreatedAt
		if r.LastStartAttemptAt.Valid {
			last = r.LastStartAttemptAt.Time
		}
		if s.cfg.Now().Sub(last) < s.cfg.CancelGrace {
			return nil // a start may still land; check again later
		}
		s.count(ctx, s.reconcile, "cancelled_unstarted")
		if _, err := s.q.MarkRunCancelled(ctx, db.MarkRunCancelledParams{NamespaceID: r.NamespaceID, ID: r.ID}); err != nil {
			return fmt.Errorf("mark cancelled: %w", err)
		}
		return nil
	}
	return nil
}

// RunReconciler calls ReconcileOnce every interval until ctx is done.
func (s *Service) RunReconciler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.ReconcileOnce(ctx); err != nil {
				if ctx.Err() == nil {
					s.logger.WarnContext(ctx, "reconcile pass failed", "error", err)
				}
				continue
			}
			if s.cfg.OnPass != nil {
				s.cfg.OnPass(ctx, interval)
			}
		}
	}
}

func (s *Service) count(ctx context.Context, c metric.Int64Counter, outcome string) {
	c.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}
