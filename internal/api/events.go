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
	"github.com/caxqueiroz/agentic-job-scheduler/internal/explain"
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
	var tokenID, userID *uuid.UUID
	if p.IsSession() {
		id := p.UserID
		userID = &id
	} else {
		id := p.TokenID
		tokenID = &id
	}
	got, err := s.runs.DeliverEventWithActor(ctx, p.NamespaceID, j.ID, m.GetName(), body, "api", tokenID, userID)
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
		pw := eventWaitToProto(w)
		pw.RunId = runID.String()
		out = append(out, pw)
	}
	return out, nil
}

// maxJobListPageSize is the largest page of ListJobEvents and ListJobEventWaits.
const maxJobListPageSize = 200

// jobListPage reads the page size and cursor of a job list.
func jobListPage(size int32, token string) (int32, cursor, bool, error) {
	n, err := pageSize(size)
	if err != nil {
		return 0, cursor{}, false, err
	}
	n = min(n, maxJobListPageSize)
	c, has, err := decodeCursor(token)
	return n, c, has, err
}

// ListJobEvents lists a job's events, newest first. Bodies are redacted like
// task inputs and never logged.
func (s *RunServer) ListJobEvents(ctx context.Context, req *connect.Request[ajsv1.ListJobEventsRequest]) (*connect.Response[ajsv1.ListJobEventsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	size, c, has, err := jobListPage(m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListJobEvents(ctx, db.ListJobEventsParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, Name: m.GetName(), RowLimit: size + 1,
		HasCursor: has, CursorReceivedAt: c.CreatedAt, CursorID: c.ID,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list job events failed", err)
	}
	resp := &ajsv1.ListJobEventsResponse{Events: make([]*ajsv1.JobEvent, 0, len(rows))}
	if len(rows) > int(size) {
		last := rows[size-1]
		resp.NextPageToken = encodeCursor(cursor{CreatedAt: last.ReceivedAt, ID: last.ID})
		rows = rows[:size]
	}
	for _, r := range rows {
		body, err := redactedEventBody(r.Body)
		if err != nil {
			return nil, s.internalError(ctx, "decode event body failed", err)
		}
		resp.Events = append(resp.Events, &ajsv1.JobEvent{
			Id: r.ID.String(), Name: r.Name, ReceivedAt: ts(r.ReceivedAt), Source: r.Source, Body: body,
		})
	}
	return connect.NewResponse(resp), nil
}

// redactedEventBody decodes a stored event body and redacts it like task
// inputs.
func redactedEventBody(raw []byte) (*structpb.Value, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("decode event body: %w", err)
	}
	out, err := structpb.NewValue(explain.Redact(v))
	if err != nil {
		return nil, fmt.Errorf("encode event body: %w", err)
	}
	return out, nil
}

// ListJobEventWaits lists the event waits of a job's runs, newest started
// first. A wait still marked waiting on a finished run is reported as
// cancelled, as GetRun does.
func (s *RunServer) ListJobEventWaits(ctx context.Context, req *connect.Request[ajsv1.ListJobEventWaitsRequest]) (*connect.Response[ajsv1.ListJobEventWaitsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	size, c, has, err := jobListPage(m.GetPageSize(), m.GetPageToken())
	if err != nil {
		return nil, err
	}
	j, err := s.job(ctx, p.NamespaceID, m.GetJobName())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListJobEventWaits(ctx, db.ListJobEventWaitsParams{
		NamespaceID: p.NamespaceID, JobID: j.ID, OpenOnly: m.GetOpenOnly(), RowLimit: size + 1,
		HasCursor: has, CursorStartedAt: c.CreatedAt, CursorRunID: c.ID, CursorTaskID: c.Name,
	})
	if err != nil {
		return nil, s.internalError(ctx, "list job event waits failed", err)
	}
	resp := &ajsv1.ListJobEventWaitsResponse{Waits: make([]*ajsv1.EventWait, 0, len(rows))}
	if len(rows) > int(size) {
		last := rows[size-1]
		resp.NextPageToken = encodeCursor(cursor{CreatedAt: last.StartedAt, ID: last.RunID, Name: last.TaskID})
		rows = rows[:size]
	}
	for _, r := range rows {
		status := r.Status
		if r.RunFinished && status == "waiting" {
			status = "cancelled"
		}
		w := eventWaitToProto(db.ListRunEventWaitsRow{
			TaskID: r.TaskID, Name: r.Name, Status: status, Since: r.Since, StartedAt: r.StartedAt,
			Deadline: r.Deadline, EventID: r.EventID, ReceivedAt: r.ReceivedAt,
		})
		w.RunId = r.RunID.String()
		resp.Waits = append(resp.Waits, w)
	}
	return connect.NewResponse(resp), nil
}
