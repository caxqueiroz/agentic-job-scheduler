package orchestrator

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// An llm task whose first attempt fails after billing tokens, then an
// approval decided through runs.Service by two racing decisions, on a real
// Temporal server and Postgres. Recorded as the "approval" replay history.
func TestDevServerAgentTasks(t *testing.T) {
	c := temporalClient(t)
	s := approvalJob(time.Hour, nil)
	s.Name = "agent-" + uuid.NewString()[:8]
	s.Tasks = append([]*ajsv1.TaskSpec{llmTask("draft", withOutputs("text"), retry(2, 100*time.Millisecond))}, s.Tasks...)
	s.Edges = append(s.Edges, edge("draft", "review"))
	s.Tasks[1].Inputs = map[string]*ajsv1.InputBinding{}
	fromOutput("draft", "draft", "text")(s.Tasks[1])

	p := newPG(t, s)
	var n atomic.Int32
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q}, p.ns.String(), map[string]taskFunc{
		"draft": func(context.Context, TaskInput) (map[string]any, error) {
			if n.Add(1) == 1 {
				return nil, temporal.NewApplicationError("model output does not match the schema: /text: type",
					"InvalidModelOutput", map[string]any{usageDetailsKey: usageMap(120, 40, pusd(1_000), true)})
			}
			return envelope(map[string]any{"text": "synthetic draft"}, usageMap(100, 30, nil, false)), nil
		},
	})
	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	ctx := context.Background()
	runID := p.newRun(t, map[string]any{})

	// Before the run exists in Temporal, nothing is waiting.
	if err := svc.SubmitDecision(ctx, p.ns, runID, decision("r0", "review", runs.DecisionApprove, "")); !errors.Is(err, runs.ErrApprovalNotFound) {
		t.Fatalf("decision before the approval: %v", err)
	}
	if err := svc.Launch(ctx, p.ns, runID, p.version); err != nil {
		t.Fatal(err)
	}
	waitApproval(t, p, runID, runs.ApprovalWaiting)
	if err := svc.SubmitDecision(ctx, uuid.New(), runID, decision("rx", "review", runs.DecisionApprove, "")); !errors.Is(err, runs.ErrRunNotFound) {
		t.Fatalf("decision from another namespace: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, d := range []string{runs.DecisionApprove, runs.DecisionReject} {
		wg.Go(func() {
			errs[i] = svc.SubmitDecision(ctx, p.ns, runID, decision("r"+d, "review", d, d+" comment"))
		})
	}
	wg.Wait()
	for _, err := range errs {
		// Both were waiting when checked, or the loser arrived after the
		// index recorded the winner.
		if err != nil && !errors.Is(err, runs.ErrApprovalNotWaiting) {
			t.Fatalf("submit decision: %v", err)
		}
	}
	wr := c.GetWorkflow(ctx, runs.WorkflowID(runID), "")
	var res RunResult
	if err := wr.Get(ctx, &res); err != nil {
		t.Fatal(err)
	}

	a, err := p.q.GetApproval(ctx, db.GetApprovalParams{NamespaceID: p.ns, RunID: runID, TaskID: "review"})
	if err != nil {
		t.Fatal(err)
	}
	rows := p.taskRows(t, runID)
	switch a.Status {
	case runs.ApprovalApproved:
		if rows["publish#1"] != "succeeded" || rows["notify#1"] != "skipped" {
			t.Fatalf("approved, rows %v", rows)
		}
	case runs.ApprovalRejected:
		if rows["publish#1"] != "skipped" || rows["notify#1"] != "succeeded" {
			t.Fatalf("rejected, rows %v", rows)
		}
	default:
		t.Fatalf("approval %+v", a)
	}
	if a.DecidedByName.String != "synthetic-reviewer" || !a.DecidedAt.Valid || a.DecidedAt.Time.Before(a.RequestedAt) {
		t.Fatalf("approval %+v", a)
	}
	if err := svc.SubmitDecision(ctx, p.ns, runID, decision("late", "review", runs.DecisionApprove, "")); !errors.Is(err, runs.ErrApprovalNotWaiting) {
		t.Fatalf("decision after the outcome: %v", err)
	}

	// Totals count the failed attempt; the unpriced call makes them incomplete.
	u, err := p.q.GetRunUsage(ctx, db.GetRunUsageParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if u.TotalInputTokens != 220 || u.TotalOutputTokens != 70 || u.TotalCostPusd != 1_000 || u.CostComplete {
		t.Fatalf("run usage %+v", u)
	}
	(&devRun{t: t, c: c}).record("approval", wr)
}

func waitApproval(t *testing.T, p *pg, runID uuid.UUID, status string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		a, err := p.q.GetApproval(context.Background(), db.GetApprovalParams{NamespaceID: p.ns, RunID: runID, TaskID: "review"})
		if err == nil && a.Status == status {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("approval never became %s", status)
}
