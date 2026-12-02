package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// eventWaitRow indexes a wait as the orchestrator does.
func (h *harness) eventWaitRow(runID, taskID, name, status string) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(), `INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status)
		SELECT namespace_id, id, $2, job_id, $3, now() - interval '1 hour', now(), now() + interval '10 hours', $4
		FROM runs WHERE id = $1`, runID, taskID, name, status); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) workflowOf(runID string) string {
	h.t.Helper()
	var wf string
	if err := h.pool.QueryRow(context.Background(), "SELECT workflow_id FROM runs WHERE id = $1", runID).Scan(&wf); err != nil {
		h.t.Fatal(err)
	}
	return wf
}

func send(c clients, job, name string, body *structpb.Value) (*ajsv1.SendEventResponse, error) {
	resp, err := c.runs.SendEvent(context.Background(), connect.NewRequest(&ajsv1.SendEventRequest{JobName: job, Name: name, Body: body}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func TestSendEvent(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	r1 := h.start(admin, "a", map[string]any{"topic": "x"})
	r2 := h.start(admin, "a", map[string]any{"topic": "y"})
	done := h.start(admin, "a", map[string]any{"topic": "z"})
	h.deploy(admin, "other")
	elsewhere := h.start(admin, "other", map[string]any{"topic": "x"})
	for _, r := range []string{r1.GetId(), r2.GetId(), done.GetId(), elsewhere.GetId()} {
		h.eventWaitRow(r, "close", "month_end_close", "waiting")
	}
	h.eventWaitRow(r1.GetId(), "other_name", "something_else", "waiting")
	if _, err := h.pool.Exec(context.Background(), "UPDATE runs SET status = 'succeeded' WHERE id = $1", done.GetId()); err != nil {
		t.Fatal(err)
	}

	runner := h.clients(h.token("team-a", auth.ScopeRun))
	body, _ := structpb.NewValue(map[string]any{"total": 42, "note": "SYNTH-EVENT-BODY"})
	resp, err := send(runner, "a", "month_end_close", body)
	if err != nil {
		t.Fatalf("SendEvent: %v", err)
	}
	if resp.GetEventId() == "" {
		t.Fatal("no event id")
	}
	if got := resp.GetDeliveredTo(); len(got) != 2 || got[0] != r1.GetId() || got[1] != r2.GetId() {
		t.Fatalf("delivered_to %v, want [%s %s]", got, r1.GetId(), r2.GetId())
	}
	sent := h.launcher.sentEvents()
	if len(sent) != 2 || sent[0].WorkflowID != h.workflowOf(r1.GetId()) || sent[1].WorkflowID != h.workflowOf(r2.GetId()) {
		t.Fatalf("signals %+v", sent)
	}
	if s := sent[0].Signal; s.EventID != resp.GetEventId() || s.Name != "month_end_close" || s.ReceivedAt.IsZero() ||
		!strings.Contains(string(s.Body), `"total":42`) {
		t.Fatalf("signal %+v", s)
	}
	var stored, source string
	if err := h.pool.QueryRow(context.Background(), "SELECT body::text, source FROM job_events WHERE id = $1", resp.GetEventId()).Scan(&stored, &source); err != nil {
		t.Fatal(err)
	}
	if source != "api" || !strings.Contains(stored, "SYNTH-EVENT-BODY") {
		t.Fatalf("stored %q from %q", stored, source)
	}
	if strings.Contains(h.logs.String(), "SYNTH-EVENT-BODY") {
		t.Fatal("the event body was logged")
	}
	if !strings.Contains(h.logs.String(), "event delivered") {
		t.Fatal("the delivery was not logged")
	}

	// With nobody waiting the event is still stored, for a later wait.
	none, err := send(runner, "a", "never_awaited", nil)
	if err != nil || len(none.GetDeliveredTo()) != 0 || none.GetEventId() == "" {
		t.Fatalf("SendEvent with no waits: %+v, %v", none, err)
	}

	reader := h.clients(h.token("team-a", auth.ScopeRead))
	_, err = send(reader, "a", "month_end_close", nil)
	wantCode(t, err, connect.CodePermissionDenied)
}

func TestSendEventErrors(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	big, _ := structpb.NewValue(strings.Repeat("x", 70*1024))
	tests := []struct {
		name string
		job  string
		ev   string
		body *structpb.Value
		code connect.Code
		msg  string
	}{
		{"unknown job", "missing", "e", nil, connect.CodeNotFound, "job not found"},
		{"bad name", "a", "Month-End", nil, connect.CodeInvalidArgument, "event name"},
		{"empty name", "a", "", nil, connect.CodeInvalidArgument, "event name"},
		{"big body", "a", "e", big, connect.CodeInvalidArgument, "event body is larger than 64 KiB"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := send(admin, tc.job, tc.ev, tc.body)
			wantCode(t, err, tc.code)
			if !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("err = %v, want %q", err, tc.msg)
			}
		})
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), "SELECT count(*) FROM job_events").Scan(&n); err != nil || n != 0 {
		t.Fatalf("events stored after errors: %d, %v", n, err)
	}
}

func TestSendEventDeliveryFailure(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	run := h.start(admin, "a", map[string]any{"topic": "x"})
	h.eventWaitRow(run.GetId(), "close", "e", "waiting")
	h.launcher.eventErr = errors.New("temporal unavailable")

	_, err := send(admin, "a", "e", nil)
	wantCode(t, err, connect.CodeUnavailable)
	var id string
	if err := h.pool.QueryRow(context.Background(), "SELECT id::text FROM job_events").Scan(&id); err != nil {
		t.Fatalf("the event was not stored: %v", err)
	}
	want := "event " + id + " was stored but could not be delivered to 1 waiting run(s); send it again"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestSendEventNamespaceIsolation(t *testing.T) {
	h := newHarness(t)
	x := h.clients(h.token("x", auth.ScopeAdmin))
	y := h.clients(h.token("y", auth.ScopeAdmin))
	h.deploy(x, "a")
	h.deploy(y, "a")
	rx := h.start(x, "a", map[string]any{"topic": "t"})
	ry := h.start(y, "a", map[string]any{"topic": "t"})
	h.eventWaitRow(rx.GetId(), "close", "e", "waiting")
	h.eventWaitRow(ry.GetId(), "close", "e", "waiting")

	resp, err := send(x, "a", "e", nil)
	if err != nil {
		t.Fatalf("SendEvent: %v", err)
	}
	if got := resp.GetDeliveredTo(); len(got) != 1 || got[0] != rx.GetId() {
		t.Fatalf("delivered_to %v", got)
	}
	sent := h.launcher.sentEvents()
	if len(sent) != 1 || sent[0].WorkflowID != h.workflowOf(rx.GetId()) {
		t.Fatalf("signals %+v: the other namespace's run was signalled", sent)
	}
	var n int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM job_events e JOIN namespaces n ON n.id = e.namespace_id WHERE n.name = 'y'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("events in namespace y: %d, %v", n, err)
	}
}

func TestGetRunEventWaits(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	run := h.start(admin, "a", map[string]any{"topic": "x"})
	ctx := context.Background()

	got, err := admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil || len(got.Msg.GetEventWaits()) != 0 {
		t.Fatalf("GetRun without waits: %v, %v", got.Msg.GetEventWaits(), err)
	}

	h.eventWaitRow(run.GetId(), "close", "month_end_close", "waiting")
	got, err = admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	ws := got.Msg.GetEventWaits()
	if len(ws) != 1 {
		t.Fatalf("waits %v", ws)
	}
	w := ws[0]
	if w.GetTaskId() != "close" || w.GetName() != "month_end_close" || w.GetStatus() != ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_WAITING ||
		w.GetSince() == nil || w.GetStartedAt() == nil || w.GetDeadline() == nil || w.GetReceivedAt() != nil || w.GetEventId() != "" {
		t.Fatalf("waiting wait %v", w)
	}
	if !w.GetDeadline().AsTime().After(w.GetStartedAt().AsTime()) || !w.GetSince().AsTime().Before(w.GetStartedAt().AsTime()) {
		t.Fatalf("times %v", w)
	}

	// A received wait carries the event and its receipt time.
	recv := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var eventID string
	if err := h.pool.QueryRow(ctx, `INSERT INTO job_events (namespace_id, job_id, name, received_at, body, source)
		SELECT namespace_id, job_id, 'month_end_close', $2, 'null', 'api' FROM runs WHERE id = $1 RETURNING id::text`, run.GetId(), recv).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, "UPDATE event_waits SET status = 'received', event_id = $2 WHERE run_id = $1", run.GetId(), eventID); err != nil {
		t.Fatal(err)
	}
	got, err = admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	w = got.Msg.GetEventWaits()[0]
	if w.GetStatus() != ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_RECEIVED || w.GetEventId() != eventID || !w.GetReceivedAt().AsTime().Equal(recv) {
		t.Fatalf("received wait %v", w)
	}
}

func TestSendEventBodyIsNotHTMLEscaped(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	body, _ := structpb.NewValue(strings.Repeat("<", 20000))
	if _, err := send(admin, "a", "month_end_close", body); err != nil {
		t.Fatalf("SendEvent with a compact body of 20 KB: %v", err)
	}
}

func TestGetRunFinishedRunNeverShowsWaiting(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	ctx := context.Background()
	for _, status := range []string{"succeeded", "failed", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			run := h.start(admin, "a", map[string]any{"topic": status})
			h.eventWaitRow(run.GetId(), "close", "month_end_close", "waiting")
			if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = $2 WHERE id = $1", run.GetId(), status); err != nil {
				t.Fatal(err)
			}
			got, err := admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
			if err != nil {
				t.Fatal(err)
			}
			ws := got.Msg.GetEventWaits()
			if len(ws) != 1 || ws[0].GetStatus() != ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_CANCELLED {
				t.Fatalf("waits of a %s run: %v", status, ws)
			}
		})
	}
	// A running run keeps its waiting wait.
	run := h.start(admin, "a", map[string]any{"topic": "live"})
	h.eventWaitRow(run.GetId(), "close", "month_end_close", "waiting")
	got, err := admin.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil || got.Msg.GetEventWaits()[0].GetStatus() != ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_WAITING {
		t.Fatalf("running run: %v, %v", got.Msg.GetEventWaits(), err)
	}
}
