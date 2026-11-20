package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/inputschema"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

const maxInputBytes = 1 << 20

// RunServer implements ajs.v1.RunService.
type RunServer struct{ *handlers }

var _ ajsv1connect.RunServiceHandler = (*RunServer)(nil)

// StartRun validates inputs, records the run and starts its workflow.
func (s *RunServer) StartRun(ctx context.Context, req *connect.Request[ajsv1.StartRunRequest]) (*connect.Response[ajsv1.StartRunResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, req.Msg.GetJobName())
	if err != nil {
		return nil, err
	}
	v, err := s.jobVersion(ctx, j, req.Msg.GetVersion())
	if err != nil {
		return nil, err
	}

	inputs := map[string]any{}
	if req.Msg.GetInputs() != nil {
		inputs = req.Msg.GetInputs().AsMap()
	}
	inputsJSON, err := inputschema.Canonical(inputs)
	if err != nil {
		return nil, invalidArgument("inputs: %v", err)
	}
	if len(inputsJSON) > maxInputBytes {
		return nil, invalidArgument("inputs are larger than %d bytes", maxInputBytes)
	}
	schema, err := s.schemas.get(v)
	if err != nil {
		return nil, s.internalError(ctx, "compile stored input schema failed", err)
	}
	if err := schema.Validate(inputsJSON); err != nil {
		var ve *inputschema.ValidationError
		if errors.As(err, &ve) {
			return nil, connect.NewError(connect.CodeInvalidArgument, ve)
		}
		return nil, invalidArgument("inputs: %v", err)
	}

	id, err := uuid.NewV7()
	if err != nil {
		return nil, s.internalError(ctx, "generate run id failed", err)
	}
	if _, err := s.q.InsertRun(ctx, db.InsertRunParams{
		ID: id, NamespaceID: p.NamespaceID, JobID: j.ID, JobVersionID: v.ID,
		Inputs: inputsJSON, WorkflowID: runs.WorkflowID(id),
	}); err != nil {
		return nil, s.internalError(ctx, "insert run failed", err)
	}
	launchErr := s.runs.Launch(ctx, p.NamespaceID, id, v.ID)
	if launchErr != nil && !errors.Is(launchErr, runs.ErrRejected) {
		return nil, s.internalError(ctx, "start run failed", launchErr)
	}
	run, err := s.getRun(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "run started", "namespace_id", p.NamespaceID.String(),
		"run_id", id.String(), "job", j.Name, "version", v.Version, "status", run.Status)
	if launchErr != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			errors.New("Temporal rejected the workflow start; run "+id.String()+" is marked failed"))
	}
	out, err := runToProto(run)
	if err != nil {
		return nil, s.internalError(ctx, "encode run failed", err)
	}
	return connect.NewResponse(&ajsv1.StartRunResponse{Run: out}), nil
}

func (s *RunServer) getRun(ctx context.Context, nsID, id uuid.UUID) (runRow, error) {
	r, err := s.q.GetRun(ctx, db.GetRunParams{NamespaceID: nsID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return runRow{}, notFound("run")
	}
	if err != nil {
		return runRow{}, s.internalError(ctx, "get run failed", err)
	}
	return fromGetRow(r), nil
}

func parseRunID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.UUID{}, invalidArgument("run_id must be a UUID")
	}
	return id, nil
}

func optTime(t *timestamppb.Timestamp) (pgtype.Timestamptz, error) {
	if t == nil {
		return pgtype.Timestamptz{}, nil
	}
	if err := t.CheckValid(); err != nil {
		return pgtype.Timestamptz{}, invalidArgument("invalid timestamp: %v", err)
	}
	return pgtype.Timestamptz{Time: t.AsTime(), Valid: true}, nil
}

// ListRuns lists runs, newest first, filtered by job, status and time.
func (s *RunServer) ListRuns(ctx context.Context, req *connect.Request[ajsv1.ListRunsRequest]) (*connect.Response[ajsv1.ListRunsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	size, err := pageSize(m.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, has, err := decodeCursor(m.GetPageToken())
	if err != nil {
		return nil, err
	}
	params := db.ListRunsParams{
		NamespaceID: p.NamespaceID, Statuses: []string{}, RowLimit: size + 1,
		HasCursor: has, CursorCreatedAt: c.CreatedAt, CursorID: c.ID,
	}
	if m.GetJobName() != "" {
		j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
		if err != nil {
			return nil, err
		}
		params.JobID = &j.ID
	}
	for _, st := range m.GetStatuses() {
		v, ok := runStatusFromProto[st]
		if !ok {
			return nil, invalidArgument("unknown status %v", st)
		}
		params.Statuses = append(params.Statuses, v)
	}
	if params.CreatedAfter, err = optTime(m.GetCreatedAfter()); err != nil {
		return nil, err
	}
	if params.CreatedBefore, err = optTime(m.GetCreatedBefore()); err != nil {
		return nil, err
	}
	rows, err := s.q.ListRuns(ctx, params)
	if err != nil {
		return nil, s.internalError(ctx, "list runs failed", err)
	}
	resp := &ajsv1.ListRunsResponse{Runs: []*ajsv1.Run{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		last := rows[len(rows)-1]
		resp.NextPageToken = encodeCursor(cursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	for _, r := range rows {
		out, err := runToProto(fromListRow(r))
		if err != nil {
			return nil, s.internalError(ctx, "encode run failed", err)
		}
		resp.Runs = append(resp.Runs, out)
	}
	return connect.NewResponse(resp), nil
}

// GetRun returns a run and its task attempts.
func (s *RunServer) GetRun(ctx context.Context, req *connect.Request[ajsv1.GetRunRequest]) (*connect.Response[ajsv1.GetRunResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseRunID(req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	r, err := s.getRun(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	tasks, err := s.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.NamespaceID, RunID: id})
	if err != nil {
		return nil, s.internalError(ctx, "list task runs failed", err)
	}
	out, err := runToProto(r)
	if err != nil {
		return nil, s.internalError(ctx, "encode run failed", err)
	}
	usage, approvals, err := s.runUsageAndApprovals(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	resp := &ajsv1.GetRunResponse{Run: out, TaskRuns: []*ajsv1.TaskRun{}, Usage: usage, Approvals: approvals}
	for _, t := range tasks {
		tr, err := taskRunToProto(t)
		if err != nil {
			return nil, s.internalError(ctx, "encode task run failed", err)
		}
		resp.TaskRuns = append(resp.TaskRuns, tr)
	}
	return connect.NewResponse(resp), nil
}

// CancelRun asks Temporal to cancel a run. The run moves to cancelling.
func (s *RunServer) CancelRun(ctx context.Context, req *connect.Request[ajsv1.CancelRunRequest]) (*connect.Response[ajsv1.CancelRunResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id, err := parseRunID(req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	switch err := s.runs.Cancel(ctx, p.NamespaceID, id); {
	case errors.Is(err, runs.ErrRunNotFound):
		return nil, notFound("run")
	case errors.Is(err, runs.ErrRunFinished):
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	case err != nil:
		return nil, s.internalError(ctx, "cancel run failed", err)
	}
	r, err := s.getRun(ctx, p.NamespaceID, id)
	if err != nil {
		return nil, err
	}
	s.logger.InfoContext(ctx, "run cancel requested", "namespace_id", p.NamespaceID.String(), "run_id", id.String())
	out, err := runToProto(r)
	if err != nil {
		return nil, s.internalError(ctx, "encode run failed", err)
	}
	return connect.NewResponse(&ajsv1.CancelRunResponse{Run: out}), nil
}
