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
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Event tasks run in the workflow itself, like approvals: the task records
// its wait, looks up an event already stored in its window, and otherwise
// waits for the ajs.event signal or its timeout.

const (
	// ActivityEventWait writes the event_waits index.
	ActivityEventWait = "ajs.IndexEventWait"
	// ActivityFindEvent looks up a stored event for a waiting task.
	ActivityFindEvent = "ajs.FindEvent"
	// ErrTypeEventNotReceived is the error type of an event task that timed out.
	ErrTypeEventNotReceived = "EventNotReceived"
	// ErrTypeEventWaitUnavailable is the error type of an event task whose
	// wait could not be recorded or whose lookup failed.
	ErrTypeEventWaitUnavailable = "EventWaitUnavailable"
	// ErrTypeInvalidEvent is the error type of an event task with an invalid config.
	ErrTypeInvalidEvent = "InvalidEventConfig"
)

// EventWaitUpdate is an index write for one event wait step.
type EventWaitUpdate struct {
	NamespaceID string    `json:"namespace_id"`
	RunID       string    `json:"run_id"`
	TaskID      string    `json:"task_id"`
	Name        string    `json:"name"`
	Since       time.Time `json:"since"`
	StartedAt   time.Time `json:"started_at"`
	Deadline    time.Time `json:"deadline"`
	Status      string    `json:"status"`
	// EventID is the event that resolved the wait, empty otherwise.
	EventID string     `json:"event_id,omitempty"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
}

// FindEventInput asks for the newest event named Name received at or after
// Since, for the job of run RunID.
type FindEventInput struct {
	NamespaceID string    `json:"namespace_id"`
	RunID       string    `json:"run_id"`
	Name        string    `json:"name"`
	Since       time.Time `json:"since"`
}

// IndexEventWait records an event wait step. Only a waiting row changes, so
// the first recorded outcome is kept.
func (a *Activities) IndexEventWait(ctx context.Context, u EventWaitUpdate) error {
	nsID, runID, err := parseRunIDs(u.NamespaceID, u.RunID)
	if err != nil {
		return temporal.NewNonRetryableApplicationError(err.Error(), errTypeInvalidRun, nil)
	}
	p := db.UpsertEventWaitParams{
		NamespaceID: nsID, RunID: runID, TaskID: u.TaskID, Name: u.Name, Since: u.Since,
		StartedAt: u.StartedAt, Deadline: u.Deadline, Status: u.Status, EndedAt: timestamp(u.EndedAt),
	}
	if u.EventID != "" {
		id, err := uuid.Parse(u.EventID)
		if err != nil {
			return temporal.NewNonRetryableApplicationError("event id: "+err.Error(), errTypeInvalidRun, nil)
		}
		p.EventID = &id
	}
	if err := a.Index.UpsertEventWait(ctx, p); err != nil {
		return fmt.Errorf("index event wait: %w", err)
	}
	return nil
}

// FindEvent returns the newest stored event in the input's window, or nil
// when there is none.
func (a *Activities) FindEvent(ctx context.Context, in FindEventInput) (*runs.EventSignal, error) {
	nsID, runID, err := parseRunIDs(in.NamespaceID, in.RunID)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), errTypeInvalidRun, nil)
	}
	e, err := a.Index.FindJobEvent(ctx, db.FindJobEventParams{
		NamespaceID: nsID, RunID: runID, Name: in.Name, Since: in.Since,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find event: %w", err)
	}
	return &runs.EventSignal{EventID: e.ID.String(), Name: e.Name, ReceivedAt: e.ReceivedAt, Body: e.Body}, nil
}

// eventWait is an event task waiting for its event.
type eventWait struct {
	id          string
	name        string
	timeout     time.Duration
	since       time.Time
	started     time.Time
	deadline    time.Time
	timer       workflow.Future
	cancelTimer workflow.CancelFunc
}

// startEvent starts event task id: record the wait, look up a stored event,
// and otherwise wait for the signal or the timeout. Until it ends it counts
// as one in-flight item.
func (r *runner) startEvent(id string, t *ajsv1.TaskSpec) {
	cfg, err := jobspec.EventTaskConfig(t)
	if err == nil && cfg.Timeout <= 0 {
		err = errors.New("an event task needs a timeout")
	}
	if err != nil {
		r.failNow(id, temporal.NewNonRetryableApplicationError(err.Error(), ErrTypeInvalidEvent, nil))
		return
	}
	start := workflow.Now(r.bg)
	w := &eventWait{
		id: id, name: cfg.Name, timeout: cfg.Timeout,
		since: start.Add(-cfg.AcceptSince), started: start, deadline: start.Add(cfg.Timeout),
	}
	if err := r.localResult(ActivityEventWait, r.eventWaitUpdate(w, runs.EventWaiting, "", nil), nil); err != nil {
		r.failNow(id, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not record the wait for event %s: %s", w.name, message(err)), ErrTypeEventWaitUnavailable, nil))
		return
	}
	r.indexAttempt(r.bg, id, 1, taskWaiting, &start, nil, "", "")
	var found *runs.EventSignal
	if err := r.localResult(ActivityFindEvent, FindEventInput{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, Name: w.name, Since: w.since,
	}, &found); err != nil {
		// End the recorded wait so the failed run never shows it waiting.
		now := workflow.Now(r.bg)
		r.local(r.bg, ActivityEventWait, r.eventWaitUpdate(w, runs.EventCancelled, "", &now))
		r.failNow(id, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("could not look up event %s: %s", w.name, message(err)), ErrTypeEventWaitUnavailable, nil))
		return
	}
	tr := r.fan[id]
	tr.next, tr.running = 1, 1
	tr.outs = make([]map[string]any, 1)
	r.inflight++
	if found != nil {
		// Not marked seen: a signal of this event may still be on its way
		// to another task of the run that waits for it.
		r.receiveEvent(w, *found)
		return
	}
	tctx, cancel := workflow.WithCancel(r.graphCtx)
	w.timer, w.cancelTimer = workflow.NewTimer(tctx, cfg.Timeout), cancel
	r.eventWaits = append(r.eventWaits, w)
}

// addEventCases makes sel wake for event signals and event timeouts.
func (r *runner) addEventCases(sel workflow.Selector) {
	sel.AddReceive(r.events, func(c workflow.ReceiveChannel, _ bool) {
		var sig runs.EventSignal
		c.Receive(r.bg, &sig)
		r.deliverEvent(sig)
	})
	for _, w := range r.eventWaits {
		sel.AddFuture(w.timer, func(f workflow.Future) {
			// An event that arrived in the same workflow task as the timer
			// wins over the timeout.
			r.drainEvents()
			if f.Get(r.bg, nil) != nil || !r.isEventWaiting(w) {
				return
			}
			r.eventTimedOut(w)
		})
	}
}

// drainEvents applies every event already delivered.
func (r *runner) drainEvents() {
	for {
		var sig runs.EventSignal
		if !r.events.ReceiveAsync(&sig) {
			return
		}
		r.deliverEvent(sig)
	}
}

// deliverEvent resolves every task waiting for the event's name, in start
// order. Repeated signals of one event and events nothing waits for are
// ignored. Only the event's id is logged, never its body.
func (r *runner) deliverEvent(sig runs.EventSignal) {
	logger := workflow.GetLogger(r.bg)
	if sig.EventID != "" {
		if r.seenEvents[sig.EventID] {
			logger.Info("duplicate event ignored", "event_id", sig.EventID)
			return
		}
		r.seenEvents[sig.EventID] = true
	}
	var matched []*eventWait
	if !r.shuttingDown {
		for _, w := range r.eventWaits {
			if w.name == sig.Name {
				matched = append(matched, w)
			}
		}
	}
	if len(matched) == 0 {
		logger.Info("event no task is waiting for ignored", "event_id", sig.EventID)
		return
	}
	// Resolving a task may start others; only the waits open now receive it.
	for _, w := range matched {
		if r.isEventWaiting(w) {
			r.receiveEvent(w, sig)
		}
	}
}

func (r *runner) isEventWaiting(w *eventWait) bool {
	for _, c := range r.eventWaits {
		if c == w {
			return true
		}
	}
	return false
}

func (r *runner) stopEventWait(w *eventWait) {
	for i, c := range r.eventWaits {
		if c == w {
			r.eventWaits = append(r.eventWaits[:i:i], r.eventWaits[i+1:]...)
			break
		}
	}
	if w.cancelTimer != nil {
		w.cancelTimer()
	}
}

// receiveEvent ends a wait with its event: the task succeeds with the
// event's id, time and body.
func (r *runner) receiveEvent(w *eventWait, sig runs.EventSignal) {
	r.stopEventWait(w)
	now := workflow.Now(r.bg)
	r.local(r.bg, ActivityEventWait, r.eventWaitUpdate(w, runs.EventReceived, sig.EventID, &now))
	var body any
	if len(sig.Body) > 0 {
		if err := json.Unmarshal(sig.Body, &body); err != nil {
			workflow.GetLogger(r.bg).Warn("event body is not JSON; using null", "event_id", sig.EventID)
			body = nil
		}
	}
	out := map[string]any{
		"event_id":    sig.EventID,
		"received_at": sig.ReceivedAt.UTC().Format(time.RFC3339Nano),
		"body":        body,
	}
	r.indexSucceeded(r.bg, w.id, 1, w.started, now, out, nil)
	r.handle(itemResult{taskID: w.id, index: -1, outputs: out})
}

// eventTimedOut fails a wait whose timeout passed.
func (r *runner) eventTimedOut(w *eventWait) {
	r.stopEventWait(w)
	now := workflow.Now(r.bg)
	r.local(r.bg, ActivityEventWait, r.eventWaitUpdate(w, runs.EventTimedOut, "", &now))
	err := temporal.NewNonRetryableApplicationError(fmt.Sprintf(
		"event %s was not received within %s (waited since %s)",
		w.name, humanDuration(w.timeout), w.started.UTC().Format(time.RFC3339)), ErrTypeEventNotReceived, nil)
	r.indexEnded(r.bg, w.id, 1, taskFailed, w.started, now, err, nil)
	r.handle(itemResult{taskID: w.id, index: -1, err: err})
}

// cancelEvents ends every waiting event task as cancelled (shutdown).
func (r *runner) cancelEvents() {
	for len(r.eventWaits) > 0 {
		w := r.eventWaits[0]
		r.stopEventWait(w)
		now := workflow.Now(r.bg)
		r.local(r.bg, ActivityEventWait, r.eventWaitUpdate(w, runs.EventCancelled, "", &now))
		r.indexEnded(r.bg, w.id, 1, taskCancelled, w.started, now, nil, nil)
		r.handle(itemResult{taskID: w.id, index: -1, cancelled: true})
	}
}

func (r *runner) eventWaitUpdate(w *eventWait, status, eventID string, ended *time.Time) EventWaitUpdate {
	return EventWaitUpdate{
		NamespaceID: r.in.NamespaceID, RunID: r.in.RunID, TaskID: w.id, Name: w.name,
		Since: w.since, StartedAt: w.started, Deadline: w.deadline,
		Status: status, EventID: eventID, EndedAt: ended,
	}
}

// localResult runs a local activity on the disconnected context and returns
// its error, decoding its result into result when result is not nil. Unlike
// local, the caller decides what a failure means.
func (r *runner) localResult(name string, arg, result any) error {
	ctx := workflow.WithLocalActivityOptions(r.bg, indexOptions)
	return workflow.ExecuteLocalActivity(ctx, name, arg).Get(ctx, result)
}

// humanDuration is d.String() without trailing zero units: 10h, 1h30m,
// 45m, 30s, 1h0m30s.
func humanDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
