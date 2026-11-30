package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// jobEventRow stores an event of a job at a chosen time and returns its ID.
func (h *harness) jobEventRow(ns, job, name, source, body string, at time.Time) string {
	h.t.Helper()
	var id string
	if err := h.pool.QueryRow(context.Background(), `INSERT INTO job_events (namespace_id, job_id, name, received_at, body, source)
		SELECT j.namespace_id, j.id, $3, $4, $5::jsonb, $6 FROM jobs j
		JOIN namespaces n ON n.id = j.namespace_id WHERE n.name = $1 AND j.name = $2 RETURNING id::text`,
		ns, job, name, at, body, source).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func TestListJobEvents(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	reader := h.clients(h.token("team-a", auth.ScopeRead))
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(admin, "a")
	h.deploy(admin, "b")
	h.deploy(other, "a")
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	first := h.jobEventRow("team-a", "a", "close", "api", `{"api_key": "SYNTH-NOT-A-REAL-KEY", "n": 1}`, base)
	h.jobEventRow("team-a", "a", "other", "webhook", `"x"`, base.Add(time.Minute))
	third := h.jobEventRow("team-a", "a", "close", "webhook", `null`, base.Add(2*time.Minute))
	h.jobEventRow("team-a", "b", "close", "api", `{}`, base.Add(3*time.Minute))
	h.jobEventRow("team-b", "a", "close", "api", `{}`, base.Add(4*time.Minute))

	list := func(req *ajsv1.ListJobEventsRequest) *ajsv1.ListJobEventsResponse {
		t.Helper()
		resp, err := reader.runs.ListJobEvents(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatalf("ListJobEvents(%v): %v", req, err)
		}
		return resp.Msg
	}

	all := list(&ajsv1.ListJobEventsRequest{JobName: "a"})
	if len(all.GetEvents()) != 3 {
		t.Fatalf("events = %v, want the 3 of job a in team-a", all.GetEvents())
	}
	for i, want := range []string{"close", "other", "close"} {
		if all.GetEvents()[i].GetName() != want {
			t.Fatalf("event %d is %q, want %q (newest first)", i, all.GetEvents()[i].GetName(), want)
		}
	}
	if all.GetEvents()[0].GetId() != third || all.GetEvents()[0].GetSource() != "webhook" ||
		!all.GetEvents()[0].GetReceivedAt().AsTime().Equal(base.Add(2*time.Minute)) {
		t.Fatalf("newest = %v", all.GetEvents()[0])
	}

	t.Run("body is redacted", func(t *testing.T) {
		e := all.GetEvents()[2]
		if e.GetId() != first {
			t.Fatalf("oldest = %v", e)
		}
		m := e.GetBody().GetStructValue().AsMap()
		if m["api_key"] != "[redacted]" || m["n"] != float64(1) {
			t.Fatalf("body = %v, want api_key redacted and n kept", m)
		}
	})
	t.Run("name filter", func(t *testing.T) {
		got := list(&ajsv1.ListJobEventsRequest{JobName: "a", Name: "close"})
		if len(got.GetEvents()) != 2 || got.GetEvents()[0].GetId() != third || got.GetEvents()[1].GetId() != first {
			t.Fatalf("events = %v", got.GetEvents())
		}
	})
	t.Run("paging", func(t *testing.T) {
		p1 := list(&ajsv1.ListJobEventsRequest{JobName: "a", PageSize: 2})
		if len(p1.GetEvents()) != 2 || p1.GetNextPageToken() == "" {
			t.Fatalf("page 1 = %v", p1)
		}
		p2 := list(&ajsv1.ListJobEventsRequest{JobName: "a", PageSize: 2, PageToken: p1.GetNextPageToken()})
		if len(p2.GetEvents()) != 1 || p2.GetEvents()[0].GetId() != first || p2.GetNextPageToken() != "" {
			t.Fatalf("page 2 = %v", p2)
		}
	})
	t.Run("errors", func(t *testing.T) {
		_, err := reader.runs.ListJobEvents(ctx, connect.NewRequest(&ajsv1.ListJobEventsRequest{JobName: "nojob"}))
		wantCode(t, err, connect.CodeNotFound)
		_, err = reader.runs.ListJobEvents(ctx, connect.NewRequest(&ajsv1.ListJobEventsRequest{JobName: "a", PageToken: "!!"}))
		wantCode(t, err, connect.CodeInvalidArgument)
	})
}

func TestListJobEventWaits(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	reader := h.clients(h.token("team-a", auth.ScopeRead))
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(admin, "a")
	h.deploy(admin, "b")
	h.deploy(other, "a")

	r1 := h.start(admin, "a", map[string]any{"topic": "1"})
	r2 := h.start(admin, "a", map[string]any{"topic": "2"})
	done := h.start(admin, "a", map[string]any{"topic": "3"})
	rb := h.start(admin, "b", map[string]any{"topic": "4"})
	ro := h.start(other, "a", map[string]any{"topic": "5"})
	h.eventWaitRow(r1.GetId(), "w_waiting", "e1", "waiting")
	h.eventWaitRow(r2.GetId(), "w_received", "e1", "received")
	h.eventWaitRow(r2.GetId(), "w_timed_out", "e1", "timed_out")
	h.eventWaitRow(r2.GetId(), "w_cancelled", "e1", "cancelled")
	h.eventWaitRow(done.GetId(), "w_orphan", "e1", "waiting")
	h.eventWaitRow(rb.GetId(), "w_other_job", "e1", "waiting")
	h.eventWaitRow(ro.GetId(), "w_other_ns", "e1", "waiting")
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'succeeded' WHERE id = $1", done.GetId()); err != nil {
		t.Fatal(err)
	}
	// Distinct start times: newest started first.
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i, task := range []string{"w_waiting", "w_received", "w_timed_out", "w_cancelled", "w_orphan"} {
		if _, err := h.pool.Exec(ctx, "UPDATE event_waits SET started_at = $2 WHERE task_id = $1", task, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	ids := func(ws []*ajsv1.EventWait) []string {
		var out []string
		for _, w := range ws {
			out = append(out, w.GetTaskId())
		}
		return out
	}
	list := func(req *ajsv1.ListJobEventWaitsRequest) *ajsv1.ListJobEventWaitsResponse {
		t.Helper()
		resp, err := reader.runs.ListJobEventWaits(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatalf("ListJobEventWaits(%v): %v", req, err)
		}
		return resp.Msg
	}

	got := list(&ajsv1.ListJobEventWaitsRequest{JobName: "a"})
	want := []string{"w_orphan", "w_cancelled", "w_timed_out", "w_received", "w_waiting"}
	if g := ids(got.GetWaits()); len(g) != len(want) || g[0] != want[0] || g[1] != want[1] || g[2] != want[2] || g[3] != want[3] || g[4] != want[4] {
		t.Fatalf("waits = %v, want %v (newest started first)", g, want)
	}
	for _, w := range got.GetWaits() {
		switch w.GetTaskId() {
		case "w_waiting":
			if w.GetRunId() != r1.GetId() {
				t.Fatalf("run_id = %q, want %s", w.GetRunId(), r1.GetId())
			}
		case "w_orphan":
			// Still marked waiting on a finished run: reported as cancelled, like GetRun.
			if w.GetRunId() != done.GetId() || w.GetStatus() != ajsv1.EventWaitStatus_EVENT_WAIT_STATUS_CANCELLED {
				t.Fatalf("orphan wait = %v", w)
			}
		}
		if w.GetRunId() == "" {
			t.Fatalf("wait %v has no run_id", w)
		}
	}

	t.Run("open_only", func(t *testing.T) {
		got := list(&ajsv1.ListJobEventWaitsRequest{JobName: "a", OpenOnly: true})
		if g := ids(got.GetWaits()); len(g) != 1 || g[0] != "w_waiting" {
			t.Fatalf("open waits = %v, want only w_waiting", g)
		}
	})
	t.Run("paging", func(t *testing.T) {
		p1 := list(&ajsv1.ListJobEventWaitsRequest{JobName: "a", PageSize: 2})
		p2 := list(&ajsv1.ListJobEventWaitsRequest{JobName: "a", PageSize: 2, PageToken: p1.GetNextPageToken()})
		p3 := list(&ajsv1.ListJobEventWaitsRequest{JobName: "a", PageSize: 2, PageToken: p2.GetNextPageToken()})
		g := append(append(ids(p1.GetWaits()), ids(p2.GetWaits())...), ids(p3.GetWaits())...)
		if len(g) != 5 || g[0] != want[0] || g[4] != want[4] || p3.GetNextPageToken() != "" || p1.GetNextPageToken() == "" {
			t.Fatalf("pages = %v %v %v", ids(p1.GetWaits()), ids(p2.GetWaits()), ids(p3.GetWaits()))
		}
	})
	t.Run("unknown job", func(t *testing.T) {
		_, err := reader.runs.ListJobEventWaits(ctx, connect.NewRequest(&ajsv1.ListJobEventWaitsRequest{JobName: "nojob"}))
		wantCode(t, err, connect.CodeNotFound)
	})
}
