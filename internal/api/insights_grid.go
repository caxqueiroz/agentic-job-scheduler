package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
)

var taskRunStatusToProto = map[string]ajsv1.TaskRunStatus{
	"pending":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_PENDING,
	"running":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_RUNNING,
	"waiting":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_WAITING,
	"succeeded": ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
	"failed":    ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED,
	"cancelled": ajsv1.TaskRunStatus_TASK_RUN_STATUS_CANCELLED,
	"skipped":   ajsv1.TaskRunStatus_TASK_RUN_STATUS_SKIPPED,
}

// rollUp combines the latest-attempt statuses of a task's rows (its fan-out
// instances) by the UI's aggregateStatus rule: running, waiting or pending
// wins, then failed, then cancelled; otherwise succeeded. All skipped is
// skipped. No statuses give "".
func rollUp(statuses []string) string {
	if len(statuses) == 0 {
		return ""
	}
	for _, s := range []string{"running", "waiting", "pending", "failed", "cancelled", "succeeded"} {
		if slices.Contains(statuses, s) {
			return s
		}
	}
	return "skipped"
}

// gridAcc accumulates the rows of one cell.
type gridAcc struct {
	latest   map[string]db.ListTaskRunsForRunsRow // row id -> latest attempt
	maxAtt   int32
	started  time.Time
	finished time.Time
	reused   bool
	insts    int32
}

// GetTaskGrid returns the job's latest runs (oldest first) and one row per
// task: the union over all versions, the latest version's DAG order first.
func (s *InsightsServer) GetTaskGrid(ctx context.Context, req *connect.Request[ajsv1.GetTaskGridRequest]) (*connect.Response[ajsv1.GetTaskGridResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	n := req.Msg.GetRuns()
	switch {
	case n < 0 || n > maxRecentRuns:
		return nil, invalidArgument("runs must be between 0 and %d", maxRecentRuns)
	case n == 0:
		n = defaultRecentRuns
	}
	job, err := s.q.GetJobByName(ctx, db.GetJobByNameParams{NamespaceID: p.NamespaceID, Name: req.Msg.GetJobName()})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("job")
		}
		return nil, s.internalError(ctx, "get job failed", err)
	}
	rows, err := s.q.ListRecentRunsOfJob(ctx, db.ListRecentRunsOfJobParams{NamespaceID: p.NamespaceID, JobID: job.ID, RowLimit: n})
	if err != nil {
		return nil, s.internalError(ctx, "list runs failed", err)
	}
	slices.Reverse(rows)
	resp := &ajsv1.GetTaskGridResponse{Runs: []*ajsv1.RunBrief{}, Rows: []*ajsv1.GridRow{}}
	if len(rows) == 0 {
		return connect.NewResponse(resp), nil
	}
	now := time.Now()
	runIdx := make(map[uuid.UUID]int, len(rows))
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		runIdx[r.ID], ids[i] = i, r.ID
		b := &ajsv1.RunBrief{Id: r.ID.String(), Status: runStatusToProto[r.Status], CreatedAt: ts(r.CreatedAt), Late: r.Late}
		if r.StartedAt.Valid {
			b.StartedAt = ts(r.StartedAt.Time)
			end := now
			if r.FinishedAt.Valid {
				b.FinishedAt = ts(r.FinishedAt.Time)
				end = r.FinishedAt.Time
			}
			b.Duration = durationpb.New(max(end.Sub(r.StartedAt.Time), 0))
		}
		resp.Runs = append(resp.Runs, b)
	}
	trs, err := s.q.ListTaskRunsForRuns(ctx, db.ListTaskRunsForRunsParams{NamespaceID: p.NamespaceID, RunIds: ids})
	if err != nil {
		return nil, s.internalError(ctx, "list task runs failed", err)
	}

	// The query orders by random run id; first-seen must follow the runs
	// oldest first. A stable sort keeps each run's rows in creation order.
	slices.SortStableFunc(trs, func(a, b db.ListTaskRunsForRunsRow) int { return runIdx[a.RunID] - runIdx[b.RunID] })

	// Group the attempts by base task and run; remember first-seen order.
	var seen []string
	acc := map[string][]*gridAcc{}
	for _, t := range trs {
		task, item := explain.SplitRowID(t.TaskID)
		cells, ok := acc[task]
		if !ok {
			seen = append(seen, task)
			cells = make([]*gridAcc, len(rows))
			acc[task] = cells
		}
		i := runIdx[t.RunID]
		a := cells[i]
		if a == nil {
			a = &gridAcc{latest: map[string]db.ListTaskRunsForRunsRow{}}
			cells[i] = a
		}
		if prev, ok := a.latest[t.TaskID]; !ok || t.Attempt > prev.Attempt {
			if !ok && item != nil {
				a.insts++
			}
			a.latest[t.TaskID] = t
		}
		a.maxAtt = max(a.maxAtt, t.Attempt)
		if t.StartedAt.Valid && (a.started.IsZero() || t.StartedAt.Time.Before(a.started)) {
			a.started = t.StartedAt.Time
		}
		if t.FinishedAt.Valid && t.FinishedAt.Time.After(a.finished) {
			a.finished = t.FinishedAt.Time
		}
		a.reused = a.reused || t.ReusedFromRunID != nil
	}

	for _, id := range s.gridOrder(ctx, p.NamespaceID, job, seen) {
		row := &ajsv1.GridRow{TaskId: id, Cells: make([]*ajsv1.TaskCell, len(rows))}
		for i := range rows {
			var a *gridAcc
			if cells := acc[id]; cells != nil {
				a = cells[i]
			}
			row.Cells[i] = gridCell(a)
		}
		resp.Rows = append(resp.Rows, row)
	}
	return connect.NewResponse(resp), nil
}

func gridCell(a *gridAcc) *ajsv1.TaskCell {
	if a == nil {
		return &ajsv1.TaskCell{}
	}
	statuses := make([]string, 0, len(a.latest))
	for _, t := range a.latest {
		statuses = append(statuses, t.Status)
	}
	st := rollUp(statuses)
	c := &ajsv1.TaskCell{Status: taskRunStatusToProto[st], Attempts: a.maxAtt, Instances: a.insts, Reused: a.reused}
	if !a.started.IsZero() {
		c.StartedAt = ts(a.started)
	}
	live := st == "pending" || st == "running" || st == "waiting"
	if !a.finished.IsZero() && !live {
		c.FinishedAt = ts(a.finished)
	}
	return c
}

// gridOrder puts the latest version's DAG order first, then the tasks only
// other versions had in first-seen order. When the latest spec cannot be
// read, it is the first-seen order alone.
func (s *InsightsServer) gridOrder(ctx context.Context, nsID uuid.UUID, job db.Job, seen []string) []string {
	v, err := s.q.GetJobVersion(ctx, db.GetJobVersionParams{NamespaceID: nsID, JobID: job.ID, Version: job.LatestVersion})
	if err != nil {
		s.logger.WarnContext(ctx, "task grid: get latest version failed", "error", err)
		return seen
	}
	g := s.graphOf(ctx, nsID, v.ID)
	if g == nil {
		return seen
	}
	order := slices.Clone(g.TopoOrder())
	for _, id := range seen {
		if !slices.Contains(order, id) {
			order = append(order, id)
		}
	}
	return order
}
