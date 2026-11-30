package api_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestListRunsWaitingFilters(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now().UTC()
	nsID := h.namespaceUUID("team-a")

	job, v := h.seedJobRow("team-a", "waiter")
	seed := func(age time.Duration) uuid.UUID {
		var id uuid.UUID
		if err := h.pool.QueryRow(ctx,
			`INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id, created_at)
			 VALUES ($1, $2, $3, 'running', gen_random_uuid()::text, $4) RETURNING id`,
			nsID, job, v, now.Add(-age)).Scan(&id); err != nil {
			t.Fatalf("insert run: %v", err)
		}
		return id
	}
	// Newest first: D, C, B, A.
	a, b, cRun, d := seed(4*time.Hour), seed(3*time.Hour), seed(2*time.Hour), seed(time.Hour)
	approval := func(run uuid.UUID, status string) {
		if _, err := h.pool.Exec(ctx,
			`INSERT INTO approvals (namespace_id, run_id, task_id, status, requested_at) VALUES ($1, $2, 't', $3, now())`,
			nsID, run, status); err != nil {
			t.Fatalf("insert approval: %v", err)
		}
	}
	approval(a, "waiting")
	approval(cRun, "approved")
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status)
		 VALUES ($1, $2, 't', $3, 'synthetic_event', now(), now(), now() + interval '1 hour', 'waiting')`,
		nsID, b, job); err != nil {
		t.Fatalf("insert event wait: %v", err)
	}

	// Another namespace's run, waiting for both.
	oj, ov := h.seedJobRow("team-b", "waiter")
	var other uuid.UUID
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO runs (namespace_id, job_id, job_version_id, status, workflow_id) VALUES ($1, $2, $3, 'running', gen_random_uuid()::text) RETURNING id`,
		h.namespaceUUID("team-b"), oj, ov).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO approvals (namespace_id, run_id, task_id, status, requested_at) VALUES ($1, $2, 't', 'waiting', now())`,
		h.namespaceUUID("team-b"), other); err != nil {
		t.Fatal(err)
	}

	c := h.clients(h.token("team-a", auth.ScopeRead))
	tests := []struct {
		name            string
		approval, event bool
		want            []uuid.UUID
	}{
		{name: "approval", approval: true, want: []uuid.UUID{a}},
		{name: "event", event: true, want: []uuid.UUID{b}},
		{name: "either", approval: true, event: true, want: []uuid.UUID{b, a}},
		{name: "neither", want: []uuid.UUID{d, cRun, b, a}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := c.runs.ListRuns(ctx, connect.NewRequest(&ajsv1.ListRunsRequest{
				WaitingForApproval: tt.approval, WaitingForEvent: tt.event,
			}))
			if err != nil {
				t.Fatal(err)
			}
			var got []uuid.UUID
			for _, r := range resp.Msg.GetRuns() {
				got = append(got, uuid.MustParse(r.GetId()))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
