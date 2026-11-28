package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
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

// eventDevJob is wait (event month_end_close) -> report, with a unique name.
func eventDevJob(timeout time.Duration, cfg map[string]any) *ajsv1.JobSpec {
	return spec("event-"+uuid.NewString()[:8], []*ajsv1.TaskSpec{
		eventTask("wait", "month_end_close", timeout, cfg),
		pyTask("report", fromOutput("body", "wait", "body")),
	}, edge("wait", "report"))
}

// An event task waits on a real Temporal server and Postgres: the event is
// stored, then signalled, as the API does, and the report task receives its
// body. Recorded as the "event_wait" replay history.
func TestDevServerEventWait(t *testing.T) {
	c := temporalClient(t)
	s := eventDevJob(time.Hour, nil)
	p := newPG(t, s)
	var (
		mu     sync.Mutex
		bodies []any
	)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q}, p.ns.String(), map[string]taskFunc{
		"report": func(_ context.Context, in TaskInput) (map[string]any, error) {
			mu.Lock()
			defer mu.Unlock()
			bodies = append(bodies, in.Args["body"])
			return nil, nil
		},
	})
	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	ctx := context.Background()
	runID := p.newRun(t, map[string]any{})
	if err := svc.Launch(ctx, p.ns, runID, p.version); err != nil {
		t.Fatal(err)
	}
	// The timer starts after the lookup, so an event stored now goes
	// through the signal path.
	waitTimerStarted(t, c, runs.WorkflowID(runID))

	body := []byte(`{"period":"2026-11","ledgers":3}`)
	ev, err := p.q.InsertJobEvent(ctx, db.InsertJobEventParams{
		NamespaceID: p.ns, JobID: p.job, Name: "month_end_close", Body: body, Source: "api",
	})
	if err != nil {
		t.Fatal(err)
	}
	open, err := p.q.ListOpenEventWaits(ctx, db.ListOpenEventWaitsParams{NamespaceID: p.ns, JobID: p.job, Name: "month_end_close"})
	if err != nil || len(open) != 1 || open[0].RunID != runID || open[0].TaskID != "wait" {
		t.Fatalf("open waits %+v, %v", open, err)
	}
	sig := runs.EventSignal{EventID: ev.ID.String(), Name: "month_end_close", ReceivedAt: ev.ReceivedAt, Body: body}
	if err := c.SignalWorkflow(ctx, open[0].WorkflowID, "", runs.EventSignalName, sig); err != nil {
		t.Fatal(err)
	}
	wr := c.GetWorkflow(ctx, runs.WorkflowID(runID), "")
	var res RunResult
	if err := wr.Get(ctx, &res); err != nil {
		t.Fatal(err)
	}
	if rows := p.taskRows(t, runID); rows["wait#1"] != "succeeded" || rows["report#1"] != "succeeded" {
		t.Fatalf("task rows %v", rows)
	}
	want := map[string]any{"period": "2026-11", "ledgers": 3.0}
	mu.Lock()
	got := bodies
	mu.Unlock()
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("report bodies %v", got)
	}
	wantEventWait(t, p, runID, ev.ID)
	(&devRun{t: t, c: c}).record("event_wait", wr)
}

// A run whose event never came is retried from the wait after the event was
// stored: the new run finds it with its lookup, without a signal.
func TestDevServerEventRetryFromWait(t *testing.T) {
	c := temporalClient(t)
	s := eventDevJob(2*time.Second, map[string]any{"accept_since": "3600s"})
	p := newPG(t, s)
	queue := startWorkers(t, c, s, &Activities{Load: p.q, Index: p.q}, p.ns.String(), nil)
	svc := runs.NewService(p.q, runs.NewTemporalLauncher(c, queue), slog.New(slog.DiscardHandler), runs.Config{})
	ctx := context.Background()
	first := p.newRun(t, map[string]any{})
	if err := svc.Launch(ctx, p.ns, first, p.version); err != nil {
		t.Fatal(err)
	}
	var res RunResult
	if err := c.GetWorkflow(ctx, runs.WorkflowID(first), "").Get(ctx, &res); err == nil {
		t.Fatal("want the first run to time out")
	}
	trs, err := p.q.ListTaskRuns(ctx, db.ListTaskRunsParams{NamespaceID: p.ns, RunID: first})
	if err != nil || len(trs) == 0 || trs[0].TaskID != "wait" || trs[0].ErrorType.String != ErrTypeEventNotReceived {
		t.Fatalf("first run task rows %+v, %v", trs, err)
	}

	ev, err := p.q.InsertJobEvent(ctx, db.InsertJobEventParams{
		NamespaceID: p.ns, JobID: p.job, Name: "month_end_close", Body: []byte(`"closed"`), Source: "api",
	})
	if err != nil {
		t.Fatal(err)
	}
	// What RetryRun does for a retry from a task.
	snap, err := svc.ReuseSnapshot(ctx, p.ns, first)
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewGraph(s)
	if err != nil {
		t.Fatal(err)
	}
	reuse, err := PlanReuse(g, snap, first.String(), "wait")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(reuse)
	if err != nil {
		t.Fatal(err)
	}
	retryID := uuid.New()
	if _, err := p.q.InsertRetryRun(ctx, db.InsertRetryRunParams{
		ID: retryID, NamespaceID: p.ns, RetryOfRunID: first, WorkflowID: runs.WorkflowID(retryID),
		TriggeredBy: runs.TriggerAPI, Reuse: data, RetryFromTaskID: pgtype.Text{String: "wait", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Launch(ctx, p.ns, retryID, p.version); err != nil {
		t.Fatal(err)
	}
	if err := c.GetWorkflow(ctx, runs.WorkflowID(retryID), "").Get(ctx, &res); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if rows := p.taskRows(t, retryID); rows["wait#1"] != "succeeded" || rows["report#1"] != "succeeded" {
		t.Fatalf("retry task rows %v", rows)
	}
	wantEventWait(t, p, retryID, ev.ID)
}

func wantEventWait(t *testing.T, p *pg, runID, eventID uuid.UUID) {
	t.Helper()
	waits, err := p.q.ListEventWaits(context.Background(), db.ListEventWaitsParams{NamespaceID: p.ns, RunID: runID})
	if err != nil {
		t.Fatal(err)
	}
	if len(waits) != 1 || waits[0].Status != runs.EventReceived || waits[0].EventID == nil || *waits[0].EventID != eventID {
		t.Fatalf("event waits %+v", waits)
	}
}

// waitTimerStarted waits until the workflow's history has a started timer.
func waitTimerStarted(t *testing.T, c client.Client, workflowID string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		it := c.GetWorkflowHistory(context.Background(), workflowID, "", false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		for it.HasNext() {
			e, err := it.Next()
			if err != nil {
				break
			}
			if e.GetEventType() == enumspb.EVENT_TYPE_TIMER_STARTED {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the workflow never started a timer")
}
