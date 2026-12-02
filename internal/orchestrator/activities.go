package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.temporal.io/sdk/temporal"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

// Activity names registered by the orchestrator worker.
const (
	ActivityLoadRun     = "ajs.LoadRun"
	ActivityRunStarted  = "ajs.IndexRunStarted"
	ActivityTaskAttempt = "ajs.IndexTaskAttempt"
	ActivityRunFinished = "ajs.IndexRunFinished"
	errTypeNotFound     = "NotFound"
	errTypeInvalidRun   = "InvalidRun"
	maxIndexErrorLength = 4000
	// maxIndexedInputBytes bounds the task inputs written to the index;
	// larger inputs are not recorded.
	maxIndexedInputBytes = 64 << 10
	defaultStartToClose  = 10 * time.Minute
)

// Config tunes the orchestrator activities. Zero values take the defaults.
type Config struct {
	// TaskQueueOverride sends every task to this queue instead of the job's
	// own queue (local development only). Empty means TaskQueueFor.
	TaskQueueOverride string
	// DefaultRunTimeout applies to jobs without a run_timeout. Zero means none.
	DefaultRunTimeout time.Duration
	// DefaultStartToClose applies to tasks without a start_to_close timeout.
	// Default 10 minutes.
	DefaultStartToClose time.Duration
}

// LoadStore reads what a run needs to start. *db.Queries implements it.
type LoadStore interface {
	GetRun(ctx context.Context, arg db.GetRunParams) (db.GetRunRow, error)
	GetJobVersionByID(ctx context.Context, arg db.GetJobVersionByIDParams) (db.JobVersion, error)
}

// IndexStore writes the run index. *db.Queries implements it.
type IndexStore interface {
	OrchestratorMarkRunRunning(ctx context.Context, arg db.OrchestratorMarkRunRunningParams) (int64, error)
	OrchestratorFinishRun(ctx context.Context, arg db.OrchestratorFinishRunParams) (db.OrchestratorFinishRunRow, error)
	OrchestratorMarkRunLate(ctx context.Context, arg db.OrchestratorMarkRunLateParams) (string, error)
	UpsertTaskRun(ctx context.Context, arg db.UpsertTaskRunParams) (int64, error)
	UpsertApproval(ctx context.Context, arg db.UpsertApprovalParams) error
	UpsertEventWait(ctx context.Context, arg db.UpsertEventWaitParams) error
	FindJobEvent(ctx context.Context, arg db.FindJobEventParams) (db.JobEvent, error)
}

// Activities are the orchestrator's own activities: loading a run and
// writing the run index.
type Activities struct {
	Load  LoadStore
	Index IndexStore
	// Scheduled records runs started by Temporal Schedules. Nil refuses them.
	Scheduled ScheduledRunStore
	Config    Config
	// Metrics records run metrics; nil records none.
	Metrics *Metrics
}

// LoadRunInput identifies the run to load.
type LoadRunInput struct {
	NamespaceID  string `json:"namespace_id"`
	RunID        string `json:"run_id"`
	JobVersionID string `json:"job_version_id"`
}

// LoadRunResult is everything the workflow reads from outside. It is
// recorded in the workflow history, so replays never read the database.
type LoadRunResult struct {
	Spec                json.RawMessage `json:"spec"`
	Inputs              json.RawMessage `json:"inputs"`
	JobName             string          `json:"job_name"`
	TaskQueue           string          `json:"task_queue"`
	DefaultRunTimeout   time.Duration   `json:"default_run_timeout"`
	DefaultStartToClose time.Duration   `json:"default_start_to_close"`
	// Reuse is set for a retry from a task: the outputs to reuse, frozen
	// when the retry was created.
	Reuse *Reuse `json:"reuse,omitempty"`
}

// LoadRun reads the run's inputs and job name and its job version's spec,
// both scoped by namespace, and picks the job's task queue.
func (a *Activities) LoadRun(ctx context.Context, in LoadRunInput) (LoadRunResult, error) {
	nsID, runID, versionID, err := parseIDs(in.NamespaceID, in.RunID, in.JobVersionID)
	if err != nil {
		return LoadRunResult{}, temporal.NewNonRetryableApplicationError(err.Error(), errTypeInvalidRun, nil)
	}
	run, err := a.Load.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return LoadRunResult{}, temporal.NewNonRetryableApplicationError("run not found", errTypeNotFound, nil)
	}
	if err != nil {
		return LoadRunResult{}, fmt.Errorf("get run: %w", err)
	}
	if run.JobVersionID != versionID {
		return LoadRunResult{}, temporal.NewNonRetryableApplicationError(
			"run belongs to another job version", errTypeInvalidRun, nil)
	}
	v, err := a.Load.GetJobVersionByID(ctx, db.GetJobVersionByIDParams{NamespaceID: nsID, ID: versionID})
	if errors.Is(err, pgx.ErrNoRows) {
		return LoadRunResult{}, temporal.NewNonRetryableApplicationError("job version not found", errTypeNotFound, nil)
	}
	if err != nil {
		return LoadRunResult{}, fmt.Errorf("get job version: %w", err)
	}
	queue := a.Config.TaskQueueOverride
	if queue == "" {
		queue = TaskQueueFor(in.NamespaceID, run.JobName)
	}
	startToClose := a.Config.DefaultStartToClose
	if startToClose <= 0 {
		startToClose = defaultStartToClose
	}
	inputs := json.RawMessage(run.Inputs)
	if len(inputs) == 0 {
		inputs = json.RawMessage(`{}`)
	}
	res := LoadRunResult{
		Spec:                json.RawMessage(v.Spec),
		Inputs:              inputs,
		JobName:             run.JobName,
		TaskQueue:           queue,
		DefaultRunTimeout:   a.Config.DefaultRunTimeout,
		DefaultStartToClose: startToClose,
	}
	if len(run.Reuse) > 0 {
		var reuse Reuse
		if err := json.Unmarshal(run.Reuse, &reuse); err != nil {
			return LoadRunResult{}, temporal.NewNonRetryableApplicationError(
				"run reuse data is invalid", errTypeInvalidRun, nil)
		}
		res.Reuse = &reuse
	}
	return res, nil
}

// RunUpdate is an index write for a run.
type RunUpdate struct {
	NamespaceID string    `json:"namespace_id"`
	RunID       string    `json:"run_id"`
	Status      string    `json:"status,omitempty"`
	Error       string    `json:"error,omitempty"`
	At          time.Time `json:"at"`
}

// TaskAttemptUpdate is an index write for one task attempt.
type TaskAttemptUpdate struct {
	NamespaceID string     `json:"namespace_id"`
	RunID       string     `json:"run_id"`
	TaskID      string     `json:"task_id"`
	Attempt     int32      `json:"attempt"`
	Status      string     `json:"status"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	Error       string     `json:"error,omitempty"`
	// Outputs are the outputs of a succeeded attempt (a JSON object).
	Outputs json.RawMessage `json:"outputs,omitempty"`
	// ErrorType is the application error type of a failed attempt.
	ErrorType string `json:"error_type,omitempty"`
	// Usage is the token use and cost of the attempt, succeeded or not.
	Usage *Usage `json:"usage,omitempty"`
	// Inputs are the attempt's resolved inputs. They are redacted before
	// they are written, so secrets never reach the index.
	Inputs map[string]any `json:"inputs,omitempty"`
	// ReusedFromRunID marks an attempt that did not run: its outputs were
	// reused from this run.
	ReusedFromRunID string `json:"reused_from_run_id,omitempty"`
}

// IndexRunStarted marks the run running.
func (a *Activities) IndexRunStarted(ctx context.Context, u RunUpdate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return err
	}
	if _, err := a.Index.OrchestratorMarkRunRunning(ctx, db.OrchestratorMarkRunRunningParams{
		NamespaceID: nsID, ID: runID, StartedAt: u.At,
	}); err != nil {
		return fmt.Errorf("index run started: %w", err)
	}
	return nil
}

// IndexRunFinished writes the run's terminal status.
func (a *Activities) IndexRunFinished(ctx context.Context, u RunUpdate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return err
	}
	row, err := a.Index.OrchestratorFinishRun(ctx, db.OrchestratorFinishRunParams{
		NamespaceID: nsID, ID: runID, Status: u.Status, Error: text(u.Error), FinishedAt: u.At,
	})
	if err := a.Metrics.runEnded(ctx, u.Status, row.StartedAt, row.FinishedAt, row.TriggeredBy, err); err != nil {
		return fmt.Errorf("index run finished: %w", err)
	}
	return nil
}

// IndexTaskAttempt records one task attempt.
func (a *Activities) IndexTaskAttempt(ctx context.Context, u TaskAttemptUpdate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return err
	}
	p := db.UpsertTaskRunParams{
		NamespaceID: nsID, RunID: runID, TaskID: u.TaskID, Attempt: u.Attempt, Status: u.Status,
		StartedAt: timestamp(u.StartedAt), FinishedAt: timestamp(u.FinishedAt), Error: text(u.Error),
		Outputs: u.Outputs, ErrorType: text(u.ErrorType), CostComplete: true,
	}
	if err := setUsage(&p, u.Usage); err != nil {
		return err
	}
	if u.Inputs != nil {
		data, err := json.Marshal(explain.RedactMap(u.Inputs))
		if err != nil {
			return fmt.Errorf("encode task inputs: %w", err)
		}
		if len(data) <= maxIndexedInputBytes {
			p.Inputs = data
		}
	}
	if u.ReusedFromRunID != "" {
		id, err := uuid.Parse(u.ReusedFromRunID)
		if err != nil {
			return fmt.Errorf("reused from run id: %w", err)
		}
		p.ReusedFromRunID = &id
	}
	n, err := a.Index.UpsertTaskRun(ctx, p)
	if err != nil {
		return fmt.Errorf("index task attempt: %w", err)
	}
	// No row changed: the attempt was already terminal (a repeated write),
	// or its run is not indexed. Either way it is not counted again.
	if n == 1 {
		a.Metrics.taskAttempt(ctx, u)
	}
	return nil
}

// setUsage copies an attempt's usage into the index write. Without usage
// LlmCalls stays nil, which leaves any usage already indexed unchanged.
func setUsage(p *db.UpsertTaskRunParams, u *Usage) error {
	if u == nil || !u.valid() {
		return nil
	}
	calls := u.Calls
	if calls == nil {
		calls = []UsageCall{}
	}
	if len(calls) > maxIndexedCalls {
		calls = calls[:maxIndexedCalls]
	}
	data, err := json.Marshal(calls)
	if err != nil {
		return fmt.Errorf("encode llm calls: %w", err)
	}
	p.InputTokens, p.OutputTokens, p.CostComplete, p.LlmCalls = u.InputTokens, u.OutputTokens, u.CostComplete, data
	if u.CostPusd != nil {
		p.CostPusd = pgtype.Int8{Int64: *u.CostPusd, Valid: true}
	}
	p.Model, p.Provider = text(u.Model), text(u.Provider)
	return nil
}

func parseIDs(ns, run, version string) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	nsID, runID, err := parseRunIDs(ns, run)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	versionID, err := uuid.Parse(version)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, fmt.Errorf("job version id: %w", err)
	}
	return nsID, runID, versionID, nil
}

func parseRunIDs(ns, run string) (uuid.UUID, uuid.UUID, error) {
	nsID, err := uuid.Parse(ns)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("namespace id: %w", err)
	}
	runID, err := uuid.Parse(run)
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("run id: %w", err)
	}
	return nsID, runID, nil
}

func text(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	if len(s) > maxIndexErrorLength {
		s = strings.ToValidUTF8(s[:maxIndexErrorLength], "")
	}
	return pgtype.Text{String: s, Valid: true}
}

func timestamp(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}
