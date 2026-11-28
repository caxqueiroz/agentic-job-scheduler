package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/structpb"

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
		if body, err = marshalEventBody(v); err != nil {
			return nil, invalidArgument("event body is not valid JSON")
		}
	}
	tokenID := p.TokenID
	got, err := s.runs.DeliverEvent(ctx, p.NamespaceID, j.ID, m.GetName(), body, "api", &tokenID)
	if err != nil {
		return nil, s.eventDeliveryError(ctx, got, err)
	}
	delivered := make([]string, 0, len(got.DeliveredTo))
	for _, id := range got.DeliveredTo {
		delivered = append(delivered, id.String())
	}
	return connect.NewResponse(&ajsv1.SendEventResponse{EventId: got.ID.String(), DeliveredTo: delivered}), nil
}

// marshalEventBody encodes an event body as compact JSON without HTML
// escaping, so that "<", ">" and "&" count as one byte against the 64 KiB
// limit.
func marshalEventBody(v *structpb.Value) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v.AsInterface()); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

// eventDeliveryError maps an error of Service.DeliverEvent to an API error.
// An event that was stored but not delivered to every waiting run is
// unavailable: the caller should send it again.
func (s *handlers) eventDeliveryError(ctx context.Context, got runs.DeliveredEvent, err error) error {
	var nd *runs.EventNotDeliveredError
	switch {
	case errors.Is(err, runs.ErrEventTooLarge):
		return invalidArgument("event body is larger than 64 KiB")
	case errors.As(err, &nd):
		return connect.NewError(connect.CodeUnavailable, fmt.Errorf(
			"event %s was stored but could not be delivered to %d waiting run(s); send it again", got.ID, nd.Failed))
	default:
		return s.internalError(ctx, "deliver event failed", err)
	}
}

// runEventWaits reads a run's event wait steps. A wait still marked waiting
// on a finished run (its closing write was lost) is reported as cancelled.
func (s *RunServer) runEventWaits(ctx context.Context, nsID, runID uuid.UUID, runStatus string) ([]*ajsv1.EventWait, error) {
	finished := runStatus == "succeeded" || runStatus == "failed" || runStatus == "cancelled"
	list, err := s.q.ListRunEventWaits(ctx, db.ListRunEventWaitsParams{NamespaceID: nsID, RunID: runID})
	if err != nil {
		return nil, s.internalError(ctx, "list event waits failed", err)
	}
	out := make([]*ajsv1.EventWait, 0, len(list))
	for _, w := range list {
		if finished && w.Status == "waiting" {
			w.Status = "cancelled"
		}
		out = append(out, eventWaitToProto(w))
	}
	return out, nil
}
