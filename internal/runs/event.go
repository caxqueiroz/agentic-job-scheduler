package runs

import (
	"encoding/json"
	"time"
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
