package mcpserver_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
)

func TestSendEvent(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	runSession := h.session(h.token("team-a", auth.ScopeRun))

	for _, tc := range []struct {
		name string
		cs   func() map[string]any
		want mcpserver.Code
	}{
		{"bad name", func() map[string]any { return map[string]any{"job_name": "digest", "name": "Month-End"} }, mcpserver.CodeInvalidArgument},
		{"long name", func() map[string]any {
			return map[string]any{"job_name": "digest", "name": "a" + strings.Repeat("b", 63)}
		}, mcpserver.CodeInvalidArgument},
		{"missing name", func() map[string]any { return map[string]any{"job_name": "digest"} }, mcpserver.CodeInvalidArgument},
		{"unknown job", func() map[string]any { return map[string]any{"job_name": "nope", "name": "ready"} }, mcpserver.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, runSession, mcpserver.ToolSendEvent, tc.cs(), nil), tc.want, mcpserver.ToolSendEvent)
		})
	}
	wantCode(t, call(t, h.session(h.token("team-a", auth.ScopeRead)), mcpserver.ToolSendEvent,
		map[string]any{"job_name": "digest", "name": "ready"}, nil), mcpserver.CodePermissionDenied, "read scope")

	var out mcpserver.SendEventOutput
	mustOK(t, call(t, runSession, mcpserver.ToolSendEvent,
		map[string]any{"job_name": "digest", "name": "month_end_close", "body": map[string]any{"total": 3, "tags": []any{"a"}}}, &out), "send_event")
	if out.EventID == "" || out.DeliveredTo == nil || len(out.DeliveredTo) != 0 {
		t.Fatalf("send_event = %+v", out)
	}
	// Any JSON value is a body, and so is none.
	mustOK(t, call(t, runSession, mcpserver.ToolSendEvent, map[string]any{"job_name": "digest", "name": "ready", "body": "go"}, &out), "string body")
	mustOK(t, call(t, runSession, mcpserver.ToolSendEvent, map[string]any{"job_name": "digest", "name": "ready"}, &out), "no body")

	var body string
	if err := h.pool.QueryRow(context.Background(),
		`SELECT body::text FROM job_events WHERE name = 'month_end_close'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != `{"tags": ["a"], "total": 3}` {
		t.Fatalf("stored body = %s", body)
	}
}

func TestGetRunShowsEventWait(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	var started mcpserver.RunOutput
	mustOK(t, call(t, h.session(h.token("team-a", auth.ScopeRun)), mcpserver.ToolStartRun,
		map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, &started), "start_run")
	runID := started.Run.RunID
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, w := range []db.UpsertEventWaitParams{
		{TaskID: "close", Name: "month_end_close", Status: "waiting"},
		{TaskID: "earlier", Name: "month_end_close", Status: "timed_out"},
	} {
		w.NamespaceID, w.RunID = h.namespaceID("team-a"), uuid.MustParse(runID)
		w.Since, w.StartedAt, w.Deadline = start, start, start.Add(10*time.Hour)
		if err := h.q.UpsertEventWait(context.Background(), w); err != nil {
			t.Fatal(err)
		}
	}

	var got mcpserver.GetRunOutput
	mustOK(t, call(t, h.session(h.token("team-a", auth.ScopeRead)), mcpserver.ToolGetRun, map[string]any{"run_id": runID}, &got), "get_run")
	byTask := map[string]mcpserver.EventWait{}
	for _, w := range got.EventWaits {
		byTask[w.TaskID] = w
	}
	if len(byTask) != 2 {
		t.Fatalf("event_waits = %+v", got.EventWaits)
	}
	w := byTask["close"]
	if w.Name != "month_end_close" || w.Status != "waiting" || w.Deadline != "2026-12-01T20:00:00Z" ||
		w.Waiting != "waiting for event month_end_close since 10:00, times out at 20:00" {
		t.Fatalf("waiting wait = %+v", w)
	}
	if o := byTask["earlier"]; o.Status != "timed_out" || o.Waiting != "" {
		t.Fatalf("ended wait = %+v", o)
	}
}
