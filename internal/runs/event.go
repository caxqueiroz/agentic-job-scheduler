package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/serviceerror"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
)

// EventSignalName is the Temporal signal carrying an external event to a
// RunJob workflow. Every event task of the run waiting for the event's name
// receives it; repeated deliveries of one event are ignored.
const EventSignalName = "ajs.event"

// Event wait statuses stored in the index.
const (
	EventWaiting   = "waiting"
	EventReceived  = "received"
	EventTimedOut  = "timed_out"
	EventCancelled = "cancelled"
)

// EventSignal is the payload of EventSignalName, and what the workflow's
// lookup of a stored event returns.
type EventSignal struct {
	EventID    string    `json:"event_id"`
	Name       string    `json:"name"`
	ReceivedAt time.Time `json:"received_at"`
	// Body is the event's JSON body; it is never logged.
	Body json.RawMessage `json:"body"`
}

// MaxEventBodyBytes bounds an event body, as compact JSON.
const MaxEventBodyBytes = 64 * 1024

// ErrEventTooLarge is returned when the event body is larger than
// MaxEventBodyBytes.
var ErrEventTooLarge = errors.New("event body is larger than 64 KiB")

// EventStore is the part of the database DeliverEvent uses.
type EventStore interface {
	InsertJobEvent(ctx context.Context, arg db.InsertJobEventParams) (db.InsertJobEventRow, error)
	ListOpenEventWaits(ctx context.Context, arg db.ListOpenEventWaitsParams) ([]db.ListOpenEventWaitsRow, error)
}

// WithEventStore returns a copy of the service that reads and writes events
// through store instead of its querier. It is for tests.
func (s *Service) WithEventStore(store EventStore) *Service {
	c := *s
	c.events = store
	return &c
}

// ErrEventNotDelivered means the event is stored, but signalling at least one
// waiting run failed for a reason other than the run being finished. Sending
// the event again is safe: a wait takes the first event it gets.
var ErrEventNotDelivered = errors.New("event not delivered to every waiting run")

// EventNotDeliveredError is the error DeliverEvent returns with
// ErrEventNotDelivered; Failed counts the runs that were not reached.
type EventNotDeliveredError struct{ Failed int }

func (e *EventNotDeliveredError) Error() string {
	return fmt.Sprintf("%v: %d run(s)", ErrEventNotDelivered, e.Failed)
}

// Is makes errors.Is match ErrEventNotDelivered.
func (e *EventNotDeliveredError) Is(target error) bool { return target == ErrEventNotDelivered }

// DeliveredEvent is the outcome of DeliverEvent.
type DeliveredEvent struct {
	ID         uuid.UUID
	ReceivedAt time.Time
	// DeliveredTo lists the runs whose signal succeeded.
	DeliveredTo []uuid.UUID
}

// SignalEvent sends an event to the workflow's current run.
func (l *TemporalLauncher) SignalEvent(ctx context.Context, workflowID string, sig EventSignal) error {
	if err := l.client.SignalWorkflow(ctx, workflowID, "", EventSignalName, sig); err != nil {
		var nf *serviceerror.NotFound
		if errors.As(err, &nf) {
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return fmt.Errorf("signal workflow with event: %w", err)
	}
	return nil
}

// DeliverEvent stores an event (source is "webhook" or "api") and signals
// the runs of the job that wait for its name. The order is fixed: the event
// is stored and committed first, then the open waits are listed, then each
// is signalled. A wait indexed after the insert is therefore either listed
// here or finds the stored event itself; one indexed before is listed. A run
// that finished, or whose signal fails, is left out of DeliveredTo; the
// event is still stored. When a signal fails with an error other than
// ErrNotFound, every other wait is still signalled and the DeliveredEvent is
// returned with an *EventNotDeliveredError (ErrEventNotDelivered). The body is never logged.
func (s *Service) DeliverEvent(ctx context.Context, nsID, jobID uuid.UUID, name string, body json.RawMessage, source string, tokenID *uuid.UUID) (DeliveredEvent, error) {
	return s.DeliverEventWithActor(ctx, nsID, jobID, name, body, source, tokenID, nil)
}

// DeliverEventWithActor is DeliverEvent recording either a token ID or an SSO user ID.
func (s *Service) DeliverEventWithActor(ctx context.Context, nsID, jobID uuid.UUID, name string, body json.RawMessage, source string, tokenID, userID *uuid.UUID) (DeliveredEvent, error) {
	if len(body) == 0 {
		body = json.RawMessage("null")
	}
	if len(body) > MaxEventBodyBytes {
		return DeliveredEvent{}, ErrEventTooLarge
	}
	ev, err := s.events.InsertJobEvent(ctx, db.InsertJobEventParams{
		NamespaceID: nsID, JobID: jobID, Name: name, Body: body, Source: source,
		SentByTokenID: tokenID, SentByUserID: userID,
	})
	if err != nil {
		return DeliveredEvent{}, fmt.Errorf("store event: %w", err)
	}
	waits, err := s.events.ListOpenEventWaits(ctx, db.ListOpenEventWaitsParams{NamespaceID: nsID, JobID: jobID, Name: name})
	if err != nil {
		return DeliveredEvent{}, fmt.Errorf("list event waits: %w", err)
	}
	sig := EventSignal{EventID: ev.ID.String(), Name: name, ReceivedAt: ev.ReceivedAt, Body: body}
	out := DeliveredEvent{ID: ev.ID, ReceivedAt: ev.ReceivedAt, DeliveredTo: []uuid.UUID{}}
	// A run with several waits for this name is signalled once: the workflow
	// hands the event to every open wait of that name.
	failed := 0
	seen := map[uuid.UUID]bool{}
	for _, w := range waits {
		if seen[w.RunID] {
			continue
		}
		seen[w.RunID] = true
		switch err := s.launcher.SignalEvent(ctx, w.WorkflowID, sig); {
		case err == nil:
			out.DeliveredTo = append(out.DeliveredTo, w.RunID)
		case errors.Is(err, ErrNotFound):
		default:
			failed++
			s.logger.WarnContext(ctx, "event signal failed", "namespace_id", nsID.String(), "run_id", w.RunID.String(),
				"event", name, "event_id", ev.ID.String(), "error", err)
		}
	}
	s.logger.InfoContext(ctx, "event delivered", "namespace_id", nsID.String(), "job", jobID.String(),
		"event", name, "event_id", ev.ID.String(), "delivered", len(out.DeliveredTo), "failed", failed)
	if failed > 0 {
		return out, &EventNotDeliveredError{Failed: failed}
	}
	return out, nil
}
