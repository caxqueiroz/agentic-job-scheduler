package mcpserver

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// approve submits an approval. The API checks scope approve and records the
// caller's token as the decider; the run's workflow applies the decision.
func (s *Server) approve(ctx context.Context, in ApproveInput) (DecisionOutput, error) {
	if err := checkComment("comment", in.Comment); err != nil {
		return DecisionOutput{}, err
	}
	resp, err := s.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{
		RunId: in.RunID, TaskId: in.TaskID, Comment: in.Comment,
	}))
	if err != nil {
		return DecisionOutput{}, fromAPI("approve", err)
	}
	return decision(in.RunID, in.TaskID, "approve", resp.Msg.GetRequestId()), nil
}

// reject submits a rejection; the reason is recorded as its comment.
func (s *Server) reject(ctx context.Context, in RejectInput) (DecisionOutput, error) {
	if strings.TrimSpace(in.Reason) == "" {
		return DecisionOutput{}, invalidArgument("reason: must not be blank")
	}
	if err := checkComment("reason", in.Reason); err != nil {
		return DecisionOutput{}, err
	}
	resp, err := s.runs.Reject(ctx, connect.NewRequest(&ajsv1.RejectRequest{
		RunId: in.RunID, TaskId: in.TaskID, Comment: in.Reason,
	}))
	if err != nil {
		return DecisionOutput{}, fromAPI("reject", err)
	}
	return decision(in.RunID, in.TaskID, "reject", resp.Msg.GetRequestId()), nil
}

// checkComment applies the API's byte limit, which the schema's character
// limit does not cover for multi-byte text.
func checkComment(field, v string) error {
	if len(v) > maxCommentBytes {
		return invalidArgument("%s: at most %d bytes of UTF-8", field, maxCommentBytes)
	}
	return nil
}

func decision(runID, taskID, d, requestID string) DecisionOutput {
	return DecisionOutput{
		RunID: runID, TaskID: taskID, Decision: d, RequestID: requestID,
		SubmittedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// sendEvent stores an event and signals the runs waiting for it. The API
// checks scope run and the event name; the body is never logged.
func (s *Server) sendEvent(ctx context.Context, in SendEventInput) (SendEventOutput, error) {
	req := &ajsv1.SendEventRequest{JobName: in.JobName, Name: in.Name}
	if in.Body != nil {
		body, err := structpb.NewValue(in.Body)
		if err != nil {
			return SendEventOutput{}, invalidArgument("body: not a JSON value: %v", err)
		}
		req.Body = body
	}
	resp, err := s.runs.SendEvent(ctx, connect.NewRequest(req))
	if err != nil {
		return SendEventOutput{}, fromAPI("send event", err)
	}
	delivered := resp.Msg.GetDeliveredTo()
	if delivered == nil {
		delivered = []string{}
	}
	return SendEventOutput{EventID: resp.Msg.GetEventId(), DeliveredTo: delivered}, nil
}
