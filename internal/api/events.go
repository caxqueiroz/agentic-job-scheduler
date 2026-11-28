package api

import (
	"context"
	"encoding/json"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// SendEvent stores an event for a job and signals the runs waiting for it.
// The body is never logged.
func (s *RunServer) SendEvent(ctx context.Context, req *connect.Request[ajsv1.SendEventRequest]) (*connect.Response[ajsv1.SendEventResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
	if err != nil {
		return nil, err
	}
	if !jobspec.EventNameRE.MatchString(m.GetName()) {
		return nil, invalidArgument("event name %q must match %s", m.GetName(), jobspec.EventNameRE)
	}
	body := json.RawMessage("null")
	if v := m.GetBody(); v != nil {
		if body, err = json.Marshal(v.AsInterface()); err != nil {
			return nil, invalidArgument("event body is not valid JSON")
		}
	}
	tokenID := p.TokenID
	got, err := s.runs.DeliverEvent(ctx, p.NamespaceID, j.ID, m.GetName(), body, "api", &tokenID)
	switch {
	case errors.Is(err, runs.ErrEventTooLarge):
		return nil, invalidArgument("event body is larger than 64 KiB")
	case err != nil:
		return nil, s.internalError(ctx, "deliver event failed", err)
	}
	delivered := make([]string, 0, len(got.DeliveredTo))
	for _, id := range got.DeliveredTo {
		delivered = append(delivered, id.String())
	}
	return connect.NewResponse(&ajsv1.SendEventResponse{EventId: got.ID.String(), DeliveredTo: delivered}), nil
}

// runEventWaits reads a run's event wait steps.
func (s *RunServer) runEventWaits(ctx context.Context, nsID, runID uuid.UUID) ([]*ajsv1.EventWait, error) {
	list, err := s.q.ListRunEventWaits(ctx, db.ListRunEventWaitsParams{NamespaceID: nsID, RunID: runID})
	if err != nil {
		return nil, s.internalError(ctx, "list event waits failed", err)
	}
	out := make([]*ajsv1.EventWait, 0, len(list))
	for _, w := range list {
		out = append(out, eventWaitToProto(w))
	}
	return out, nil
}
