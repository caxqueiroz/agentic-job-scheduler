package orchestrator

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// eventStart is the workflow start time of the event tests.
var eventStart = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// Synthetic event ids.
const (
	eventOne = "00000000-0000-4000-8000-0000000000e1"
	eventTwo = "00000000-0000-4000-8000-0000000000e2"
)

// eventTask is an event task waiting for name, timing out after timeout
// (none when zero), with extra config.
func eventTask(id, name string, timeout time.Duration, cfg map[string]any) *ajsv1.TaskSpec {
	m := map[string]any{"name": name}
	for k, v := range cfg {
		m[k] = v
	}
	config, err := structpb.NewStruct(m)
	if err != nil {
		panic(err)
	}
	t := &ajsv1.TaskSpec{
		Id: id, Kind: ajsv1.TaskKind_TASK_KIND_EVENT, Config: config,
		Outputs: []*ajsv1.TaskOutput{{Name: "event_id"}, {Name: "received_at"}, {Name: "body"}},
	}
	if timeout > 0 {
		t.Timeouts = &ajsv1.Timeouts{EventWait: durationpb.New(timeout)}
	}
	return t
}

// eventJob is: wait (event month_end_close, 10h, accept_since 1h) -> report.
func eventJob() *ajsv1.JobSpec {
	return spec("close", []*ajsv1.TaskSpec{
		eventTask("wait", "month_end_close", 10*time.Hour, map[string]any{"accept_since": "3600s"}),
		pyTask("report", fromOutput("body", "wait", "body")),
	}, edge("wait", "report"))
}

func newEventHarness(t *testing.T, s *ajsv1.JobSpec) *harness {
	t.Helper()
	h := newHarness(t, s, nil)
	h.env.SetStartTime(eventStart)
	return h
}

func eventSignal(id, name string, at time.Time, body string) runs.EventSignal {
	return runs.EventSignal{EventID: id, Name: name, ReceivedAt: at, Body: []byte(body)}
}

func (h *harness) sendEventAt(d time.Duration, sigs ...runs.EventSignal) {
	h.env.RegisterDelayedCallback(func() {
		for _, s := range sigs {
			h.env.SignalWorkflow(runs.EventSignalName, s)
		}
	}, d)
}

func taskOutputs(t *testing.T, h *harness, id string) map[string]any {
	t.Helper()
	rows := h.store.attemptRows(id)
	if len(rows) != 1 || rows[0].Status != taskSucceeded {
		t.Fatalf("%s rows %+v", id, rows)
	}
	return decodeJSON(t, rows[0].Outputs)
}

func TestEventReceivedBySignal(t *testing.T) {
	h := newEventHarness(t, eventJob())
	at := eventStart.Add(time.Hour)
	h.sendEventAt(time.Hour, eventSignal(eventOne, "month_end_close", at, `{"period":"2026-11","ok":true}`))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{"wait#1": "succeeded", "report#1": "succeeded"})
	body := map[string]any{"period": "2026-11", "ok": true}
	want := map[string]any{"event_id": eventOne, "received_at": "2026-12-01T11:00:00Z", "body": body}
	if got := taskOutputs(t, h, "wait"); !reflect.DeepEqual(got, want) {
		t.Fatalf("outputs %v, want %v", got, want)
	}
	if r := h.calls.of("report"); len(r) != 1 || !reflect.DeepEqual(r[0].Args["body"], body) {
		t.Fatalf("report calls %+v", r)
	}
	w := h.store.eventWait("wait")
	if w.Status != runs.EventReceived || w.EventID == nil || w.EventID.String() != eventOne || !w.EndedAt.Valid ||
		w.Name != "month_end_close" || !w.StartedAt.Equal(eventStart) || !w.Since.Equal(eventStart.Add(-time.Hour)) ||
		!w.Deadline.Equal(eventStart.Add(10*time.Hour)) || w.NamespaceID != testNS || w.RunID != testRun {
		t.Fatalf("event wait %+v", w)
	}
	if got := strings.Join(h.store.eventWaitLog, ","); got != "wait=waiting,wait=received" {
		t.Fatalf("event wait writes %s", got)
	}
	if len(h.store.lookups) != 1 || !h.store.lookups[0].Since.Equal(eventStart.Add(-time.Hour)) ||
		h.store.lookups[0].Name != "month_end_close" {
		t.Fatalf("lookups %+v", h.store.lookups)
	}
	// The attempt row says waiting before the event came.
	if rows := h.store.attempts; rows[0].TaskID != "wait" || rows[0].Status != taskWaiting {
		t.Fatalf("first attempt write %+v", rows[0])
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

// A stored event in the window resolves the task at once: no timer runs
// and no signal is needed.
func TestEventFoundAtStart(t *testing.T) {
	h := newEventHarness(t, eventJob())
	id := uuid.MustParse(eventOne)
	h.store.storedEvent = &db.JobEvent{
		ID: id, NamespaceID: testNS, Name: "month_end_close",
		ReceivedAt: eventStart.Add(-30 * time.Minute), Body: []byte(`[1,2]`),
	}
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"event_id": eventOne, "received_at": "2026-12-01T09:30:00Z", "body": []any{1.0, 2.0}}
	if got := taskOutputs(t, h, "wait"); !reflect.DeepEqual(got, want) {
		t.Fatalf("outputs %v, want %v", got, want)
	}
	if w := h.store.eventWait("wait"); w.Status != runs.EventReceived || w.EventID == nil || *w.EventID != id {
		t.Fatalf("event wait %+v", w)
	}
	// Workflow time never moved: nothing waited.
	if f := h.store.final(); !f.FinishedAt.Equal(eventStart) {
		t.Fatalf("finished at %v", f.FinishedAt)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestEventTimesOut(t *testing.T) {
	h := newEventHarness(t, eventJob())
	// An event after the timeout is ignored.
	h.sendEventAt(11*time.Hour, eventSignal(eventOne, "month_end_close", eventStart.Add(11*time.Hour), `{}`))
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	wantRows(t, h, map[string]string{"wait#1": "failed", "report#1": "skipped"})
	const msg = "event month_end_close was not received within 10h (waited since 2026-12-01T10:00:00Z)"
	rows := h.store.attemptRows("wait")
	if rows[0].ErrorType.String != ErrTypeEventNotReceived || rows[0].Error.String != msg {
		t.Fatalf("wait row %+v", rows[0])
	}
	if got := rows[0].FinishedAt.Time.Sub(rows[0].StartedAt.Time); got != 10*time.Hour {
		t.Fatalf("waited %v", got)
	}
	if w := h.store.eventWait("wait"); w.Status != runs.EventTimedOut || w.EventID != nil || !w.EndedAt.Valid {
		t.Fatalf("event wait %+v", w)
	}
	wantFinal(t, h, runs.StatusFailed, "task wait failed: "+msg)
}

// An event delivered just before the timeout wins over it.
func TestEventSignalJustBeforeTimeout(t *testing.T) {
	h := newEventHarness(t, eventJob())
	h.sendEventAt(10*time.Hour-time.Millisecond, eventSignal(eventOne, "month_end_close", eventStart, `null`))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if w := h.store.eventWait("wait"); w.Status != runs.EventReceived {
		t.Fatalf("event wait %+v", w)
	}
	if out := taskOutputs(t, h, "wait"); out["body"] != nil {
		t.Fatalf("outputs %v", out)
	}
}

func TestEventSignalForOtherNameIgnored(t *testing.T) {
	h := newEventHarness(t, eventJob())
	h.sendEventAt(time.Hour, eventSignal(eventOne, "payroll_done", eventStart, `{}`))
	h.sendEventAt(2*time.Hour, eventSignal(eventTwo, "month_end_close", eventStart, `{}`))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if out := taskOutputs(t, h, "wait"); out["event_id"] != eventTwo {
		t.Fatalf("outputs %v", out)
	}
	if rows := h.store.attemptRows("wait"); rows[0].FinishedAt.Time.Sub(eventStart) != 2*time.Hour {
		t.Fatalf("wait row %+v", rows[0])
	}
}

// first -> second, both waiting for the same name: a repeated delivery of
// the event that resolved first does not resolve second.
func TestEventDuplicateSignalIgnored(t *testing.T) {
	h := newEventHarness(t, spec("twice", []*ajsv1.TaskSpec{
		eventTask("first", "month_end_close", 10*time.Hour, nil),
		eventTask("second", "month_end_close", 10*time.Hour, nil),
	}, edge("first", "second")))
	h.sendEventAt(time.Hour, eventSignal(eventOne, "month_end_close", eventStart, `{}`))
	h.sendEventAt(2*time.Hour, eventSignal(eventOne, "month_end_close", eventStart, `{}`))
	h.sendEventAt(3*time.Hour, eventSignal(eventTwo, "month_end_close", eventStart, `{}`))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if out := taskOutputs(t, h, "first"); out["event_id"] != eventOne {
		t.Fatalf("first outputs %v", out)
	}
	if out := taskOutputs(t, h, "second"); out["event_id"] != eventTwo {
		t.Fatalf("second outputs %v", out)
	}
}

func TestEventSignalResolvesAllWaitsForName(t *testing.T) {
	h := newEventHarness(t, spec("both", []*ajsv1.TaskSpec{
		eventTask("a", "month_end_close", 10*time.Hour, nil),
		eventTask("b", "month_end_close", 5*time.Hour, nil),
		eventTask("c", "payroll_done", time.Hour, nil),
	}, edge("c", "a")))
	h.sendEventAt(30*time.Minute, eventSignal(eventTwo, "payroll_done", eventStart, `{}`))
	h.sendEventAt(time.Hour, eventSignal(eventOne, "month_end_close", eventStart, `{"n":1}`))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if out := taskOutputs(t, h, id); out["event_id"] != eventOne {
			t.Fatalf("%s outputs %v", id, out)
		}
	}
	// b started first (a waited for c), so b resolves first.
	if got := strings.Join(h.store.eventWaitLog, ","); got != "b=waiting,c=waiting,c=received,a=waiting,b=received,a=received" {
		t.Fatalf("event wait writes %s", got)
	}
}

// a waits; the event is stored and signalled, but before the signal is
// handled b starts and finds the stored event with its lookup. The signal
// still resolves a: only signals are deduplicated, not lookups.
func TestEventSignalAfterLookupFoundSameEvent(t *testing.T) {
	h := newEventHarness(t, spec("race", []*ajsv1.TaskSpec{
		eventTask("a", "month_end_close", 10*time.Hour, nil),
		eventTask("c", "payroll_done", 10*time.Hour, nil),
		eventTask("b", "month_end_close", 10*time.Hour, nil),
	}, edge("c", "b")))
	h.env.RegisterDelayedCallback(func() {
		h.store.mu.Lock()
		h.store.storedEvent = &db.JobEvent{
			ID: uuid.MustParse(eventOne), NamespaceID: testNS, Name: "month_end_close",
			ReceivedAt: eventStart.Add(time.Hour), Body: []byte(`{}`),
		}
		h.store.mu.Unlock()
		h.env.SignalWorkflow(runs.EventSignalName, eventSignal(eventTwo, "payroll_done", eventStart, `{}`))
		h.env.SignalWorkflow(runs.EventSignalName, eventSignal(eventOne, "month_end_close", eventStart.Add(time.Hour), `{}`))
	}, time.Hour)
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if out := taskOutputs(t, h, id); out["event_id"] != eventOne {
			t.Fatalf("%s outputs %v", id, out)
		}
	}
}

func TestEventIndexFailureFailsTask(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*fakeStore)
		msg   string
	}{
		{"index write", func(f *fakeStore) { f.eventWaitErr = errors.New("database unavailable") },
			"could not record the wait for event month_end_close: "},
		{"lookup", func(f *fakeStore) { f.findErr = errors.New("database unavailable") },
			"could not look up event month_end_close: "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newEventHarness(t, eventJob())
			tt.setup(h.store)
			if _, err := h.run(); err == nil {
				t.Fatal("want failure")
			}
			wantRows(t, h, map[string]string{"wait#1": "failed", "report#1": "skipped"})
			row := h.store.attemptRows("wait")[0]
			if row.ErrorType.String != ErrTypeEventWaitUnavailable || !strings.HasPrefix(row.Error.String, tt.msg) ||
				!strings.Contains(row.Error.String, "database unavailable") {
				t.Fatalf("wait row %+v", row)
			}
			wantFinal(t, h, runs.StatusFailed, tt.msg)
		})
	}
}

// A failed lookup ends the recorded wait, so the run never shows a task
// waiting for an event after it failed.
func TestEventLookupFailureEndsWait(t *testing.T) {
	h := newEventHarness(t, eventJob())
	h.store.findErr = errors.New("database unavailable")
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if got := strings.Join(h.store.eventWaitLog, ","); got != "wait=waiting,wait=cancelled" {
		t.Fatalf("event wait writes %s", got)
	}
	if w := h.store.eventWait("wait"); w.EventID != nil || !w.EndedAt.Valid {
		t.Fatalf("event wait %+v", w)
	}
}

func TestCancelWhileWaitingForEvent(t *testing.T) {
	h := newEventHarness(t, eventJob())
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, time.Hour)
	h.sendEventAt(2*time.Hour, eventSignal(eventOne, "month_end_close", eventStart, `{}`))
	if _, err := h.run(); err == nil {
		t.Fatal("want cancelled")
	}
	wantRows(t, h, map[string]string{"wait#1": "cancelled", "report#1": "skipped"})
	if w := h.store.eventWait("wait"); w.Status != runs.EventCancelled || w.EventID != nil || !w.EndedAt.Valid {
		t.Fatalf("event wait %+v", w)
	}
	wantFinal(t, h, runs.StatusCancelled, "")
}

func TestRunTimeoutWhileWaitingForEvent(t *testing.T) {
	s := eventJob()
	s.RunTimeout = durationpb.New(30 * time.Minute)
	h := newEventHarness(t, s)
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if w := h.store.eventWait("wait"); w.Status != runs.EventCancelled {
		t.Fatalf("event wait %+v", w)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out after 30m0s")
}

func TestEventConfigErrors(t *testing.T) {
	for _, tt := range []struct {
		name    string
		task    *ajsv1.TaskSpec
		errType string
		msg     string
	}{
		{"bad name", eventTask("wait", "Month-End", time.Hour, nil), ErrTypeInvalidEvent, "event name"},
		{"no timeout", eventTask("wait", "month_end_close", 0, nil), ErrTypeInvalidEvent, "needs a timeout"},
		{"bad accept_since", eventTask("wait", "month_end_close", time.Hour, map[string]any{"accept_since": "soon"}),
			ErrTypeInvalidEvent, "accept_since"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newEventHarness(t, spec("bad", []*ajsv1.TaskSpec{tt.task}))
			if _, err := h.run(); err == nil {
				t.Fatal("want failure")
			}
			row := h.store.attemptRows("wait")[0]
			if row.Status != taskFailed || row.ErrorType.String != tt.errType || !strings.Contains(row.Error.String, tt.msg) {
				t.Fatalf("wait row %+v", row)
			}
			if len(h.store.eventWaitLog) != 0 {
				t.Fatalf("event wait writes %v", h.store.eventWaitLog)
			}
		})
	}
	t.Run("fan-out", func(t *testing.T) {
		wait := eventTask("wait", "month_end_close", time.Hour, nil)
		wait.Inputs = map[string]*ajsv1.InputBinding{}
		fanOutOver("list", "items", "item", 0)(wait)
		s := spec("fan", []*ajsv1.TaskSpec{pyTask("list", withOutputs("items")), wait}, edge("list", "wait"))
		h := newHarness(t, s, map[string]taskFunc{"list": succeed(map[string]any{"items": []any{1, 2}})})
		if _, err := h.run(); err == nil {
			t.Fatal("want failure")
		}
		if row := h.store.attemptRows("wait")[0]; row.ErrorType.String != ErrTypeUnsupportedFanOut {
			t.Fatalf("wait row %+v", row)
		}
		wantFinal(t, h, runs.StatusFailed, "cannot fan out")
	})
}

func TestHumanDuration(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want string
	}{
		{10 * time.Hour, "10h"},
		{90 * time.Minute, "1h30m"},
		{45 * time.Minute, "45m"},
		{30 * time.Second, "30s"},
		{time.Hour + 30*time.Second, "1h0m30s"},
		{10 * time.Minute, "10m"},
		{1500 * time.Millisecond, "1.5s"},
	} {
		if got := humanDuration(tt.d); got != tt.want {
			t.Errorf("humanDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}
