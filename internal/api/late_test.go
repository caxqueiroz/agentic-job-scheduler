package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/api"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// lateClock is a settable clock for the handlers.
type lateClock struct{ now time.Time }

func (c *lateClock) Now() time.Time { return c.now }

func markLate(t *testing.T, h *harness, runID string, due time.Time) {
	t.Helper()
	if _, err := h.pool.Exec(context.Background(), "UPDATE runs SET late_at = $1 WHERE id = $2", due, runID); err != nil {
		t.Fatal(err)
	}
}

func TestGetRunLateBy(t *testing.T) {
	clock := &lateClock{now: time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)}
	h := newHarness(t, func(d *api.Deps) { d.Now = clock.Now })
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	onTime := h.start(c, "a", map[string]any{"topic": "x"})
	running := h.start(c, "a", map[string]any{"topic": "x"})
	failed := h.start(c, "a", map[string]any{"topic": "x"})

	due := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	markLate(t, h, running.GetId(), due)
	markLate(t, h, failed.GetId(), due)
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'failed', finished_at = $1 WHERE id = $2",
		due.Add(20*time.Minute), failed.GetId()); err != nil {
		t.Fatal(err)
	}
	get := func(id string) *ajsv1.Run {
		t.Helper()
		resp, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: id}))
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		return resp.Msg.GetRun()
	}

	if r := get(onTime.GetId()); r.GetLateAt() != nil || r.GetLateBy() != nil {
		t.Fatalf("on-time run has late_at %v, late_by %v", r.GetLateAt(), r.GetLateBy())
	}
	r := get(running.GetId())
	if !r.GetLateAt().AsTime().Equal(due) || r.GetLateBy().AsDuration() != time.Hour {
		t.Fatalf("running: late_at %v, late_by %v; want %v, 1h", r.GetLateAt().AsTime(), r.GetLateBy().AsDuration(), due)
	}
	clock.now = clock.now.Add(30 * time.Minute)
	if got := get(running.GetId()).GetLateBy().AsDuration(); got != 90*time.Minute {
		t.Fatalf("late_by after the clock moved = %v, want 1h30m", got)
	}
	// A finished run keeps finished_at - late_at, whatever the clock says.
	if got := get(failed.GetId()).GetLateBy().AsDuration(); got != 20*time.Minute {
		t.Fatalf("failed run late_by = %v, want 20m", got)
	}
}

func TestListRunsLate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	due := time.Now().Add(-time.Hour)
	var late []*ajsv1.Run
	for range 3 {
		r := h.start(c, "a", map[string]any{"topic": "x"})
		markLate(t, h, r.GetId(), due)
		late = append(late, r)
	}
	h.start(c, "a", map[string]any{"topic": "x"})
	if _, err := h.pool.Exec(ctx, "UPDATE runs SET status = 'failed' WHERE id = $1", late[0].GetId()); err != nil {
		t.Fatal(err)
	}
	// A late run in another namespace never shows.
	other := h.clients(h.token("team-b", auth.ScopeAdmin))
	h.deploy(other, "a")
	markLate(t, h, h.start(other, "a", map[string]any{"topic": "x"}).GetId(), due)

	ids := func(req *ajsv1.ListRunsRequest) []string {
		t.Helper()
		var out []string
		for {
			resp, err := c.runs.ListRuns(ctx, connect.NewRequest(req))
			if err != nil {
				t.Fatalf("ListRuns: %v", err)
			}
			for _, r := range resp.Msg.GetRuns() {
				if r.GetLateAt() == nil {
					t.Fatalf("run %s listed without late_at", r.GetId())
				}
				out = append(out, r.GetId())
			}
			if resp.Msg.GetNextPageToken() == "" {
				return out
			}
			req.PageToken = resp.Msg.GetNextPageToken()
		}
	}
	if got := ids(&ajsv1.ListRunsRequest{Late: true}); len(got) != 3 {
		t.Fatalf("late runs = %d, want 3", len(got))
	}
	both := ids(&ajsv1.ListRunsRequest{Late: true, Statuses: []ajsv1.RunStatus{ajsv1.RunStatus_RUN_STATUS_FAILED}})
	if len(both) != 1 || both[0] != late[0].GetId() {
		t.Fatalf("late and failed = %v, want only %s", both, late[0].GetId())
	}
	paged := ids(&ajsv1.ListRunsRequest{Late: true, PageSize: 2})
	seen := map[string]bool{}
	for _, id := range paged {
		if seen[id] {
			t.Fatalf("run %s repeated", id)
		}
		seen[id] = true
	}
	if len(seen) != 3 {
		t.Fatalf("paged late runs = %d, want 3", len(seen))
	}
	// Without the filter the on-time run is back.
	all, err := c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{}))
	if err != nil || len(all.Msg.GetRuns()) != 4 {
		t.Fatalf("all runs = %v, %v; want 4", all, err)
	}
}
