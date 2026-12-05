package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// maxCommentBytes bounds an approval comment.
const maxCommentBytes = 4096

// Approve submits an approval for a waiting approval task.
func (s *RunServer) Approve(ctx context.Context, req *connect.Request[ajsv1.ApproveRequest]) (*connect.Response[ajsv1.ApproveResponse], error) {
	m := req.Msg
	id, err := s.decide(ctx, m.GetRunId(), m.GetTaskId(), m.GetComment(), runs.DecisionApprove)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.ApproveResponse{RequestId: id}), nil
}

// Reject submits a rejection for a waiting approval task.
func (s *RunServer) Reject(ctx context.Context, req *connect.Request[ajsv1.RejectRequest]) (*connect.Response[ajsv1.RejectResponse], error) {
	m := req.Msg
	id, err := s.decide(ctx, m.GetRunId(), m.GetTaskId(), m.GetComment(), runs.DecisionReject)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.RejectResponse{RequestId: id}), nil
}

// decide signals a decision to the run's workflow and returns its request
// id. The workflow decides which decision wins. Comments are never logged.
func (s *RunServer) decide(ctx context.Context, runIDText, taskID, comment, decision string) (string, error) {
	p, err := principal(ctx)
	if err != nil {
		return "", err
	}
	runID, err := parseRunID(runIDText)
	if err != nil {
		return "", err
	}
	if taskID == "" {
		return "", invalidArgument("task_id is required")
	}
	if len(comment) > maxCommentBytes {
		return "", invalidArgument("comment is longer than %d bytes", maxCommentBytes)
	}
	decider := runs.Decider{Name: p.ActorName()}
	if p.IsSession() {
		decider.UserID = p.UserID.String()
	} else {
		tok, err := s.q.GetToken(ctx, db.GetTokenParams{NamespaceID: p.NamespaceID, ID: p.TokenID})
		if err != nil {
			return "", s.internalError(ctx, "look up the caller's token failed", err)
		}
		decider.TokenID = p.TokenID.String()
		decider.Name = tok.Name
	}
	reqID, err := uuid.NewV7()
	if err != nil {
		return "", s.internalError(ctx, "generate request id failed", err)
	}
	sig := runs.ApprovalSignal{
		RequestID: reqID.String(), TaskID: taskID, Decision: decision, Comment: comment,
		DecidedBy:   decider,
		SubmittedAt: time.Now().UTC(),
	}
	switch err := s.runs.SubmitDecision(ctx, p.NamespaceID, runID, sig); {
	case errors.Is(err, runs.ErrRunNotFound):
		return "", notFound("run")
	case errors.Is(err, runs.ErrApprovalNotFound):
		return "", notFound("approval task")
	case errors.Is(err, runs.ErrApprovalNotWaiting), errors.Is(err, runs.ErrRunFinished):
		return "", connect.NewError(connect.CodeFailedPrecondition, errors.New("the approval is not waiting for a decision"))
	case err != nil:
		return "", s.internalError(ctx, "submit approval decision failed", err)
	}
	s.logger.InfoContext(ctx, "approval decision submitted", "namespace_id", p.NamespaceID.String(),
		"run_id", runID.String(), "task_id", taskID, "decision", decision, "request_id", sig.RequestID,
		"actor_id", p.ActorID().String())
	return sig.RequestID, nil
}

// runUsageAndApprovals reads a run's usage totals and approval steps.
func (s *RunServer) runUsageAndApprovals(ctx context.Context, nsID, runID uuid.UUID) (*ajsv1.Usage, []*ajsv1.Approval, error) {
	u, err := s.q.GetRunUsage(ctx, db.GetRunUsageParams{NamespaceID: nsID, RunID: runID})
	if err != nil {
		return nil, nil, s.internalError(ctx, "get run usage failed", err)
	}
	list, err := s.q.ListApprovals(ctx, db.ListApprovalsParams{NamespaceID: nsID, RunID: runID})
	if err != nil {
		return nil, nil, s.internalError(ctx, "list approvals failed", err)
	}
	approvals := make([]*ajsv1.Approval, 0, len(list))
	for _, a := range list {
		approvals = append(approvals, approvalToProto(a))
	}
	return usageToProto(u.TotalInputTokens, u.TotalOutputTokens, u.TotalCostPusd, u.CostComplete), approvals, nil
}
