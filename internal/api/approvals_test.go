package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// waitingApproval records an approval step of run as the orchestrator does.
func (h *harness) approvalRow(runID, taskID, status string) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(), `INSERT INTO approvals (namespace_id, run_id, task_id, message, status, requested_at)
		SELECT namespace_id, id, $2, 'Publish?', $3, now() FROM runs WHERE id = $1`, runID, taskID, status); err != nil {
		h.t.Fatal(err)
	}
}

func TestApproveAndReject(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(admin, "a")
	run := h.start(admin, "a", map[string]any{"topic": "x"})
	h.approvalRow(run.GetId(), "review", runs.ApprovalWaiting)
	h.approvalRow(run.GetId(), "done", runs.ApprovalApproved)
	approver := h.clients(h.token("team-a", auth.ScopeApprove))

	const secretComment = "SYNTH-COMMENT-do-not-log"
	resp, err := approver.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{
		RunId: run.GetId(), TaskId: "review", Comment: secretComment,
	}))
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if _, err := uuid.Parse(resp.Msg.GetRequestId()); err != nil {
		t.Fatalf("request id %q", resp.Msg.GetRequestId())
	}
	rej, err := approver.runs.Reject(ctx, connect.NewRequest(&ajsv1.RejectRequest{RunId: run.GetId(), TaskId: "review"}))
	if err != nil {
		t.Fatalf("Reject: %v", err)
	}
	sent := h.launcher.sent()
	if len(sent) != 2 {
		t.Fatalf("signals %+v", sent)
	}
	first := sent[0]
	if first.Decision != runs.DecisionApprove || first.TaskID != "review" || first.Comment != secretComment ||
		first.RequestID != resp.Msg.GetRequestId() || first.DecidedBy.Name != "test" || first.DecidedBy.TokenID == "" ||
		first.SubmittedAt.IsZero() {
		t.Fatalf("approve signal %+v", first)
	}
	if sent[1].Decision != runs.DecisionReject || sent[1].RequestID != rej.Msg.GetRequestId() || sent[1].RequestID == first.RequestID {
		t.Fatalf("reject signal %+v", sent[1])
	}
	if strings.Contains(h.logs.String(), secretComment) {
		t.Fatal("the approval comment was logged")
	}
	if !strings.Contains(h.logs.String(), "approval decision submitted") {
		t.Fatal("the decision was not logged")
	}

	tests := []struct {
		name string
		run  string
		task string
		code connect.Code
	}{
		{"already decided", run.GetId(), "done", connect.CodeFailedPrecondition},
		{"not an approval task", run.GetId(), "fetch", connect.CodeNotFound},
		{"unknown run", uuid.NewString(), "review", connect.CodeNotFound},
		{"bad run id", "nope", "review", connect.CodeInvalidArgument},
		{"no task id", run.GetId(), "", connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := approver.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{RunId: tt.run, TaskId: tt.task}))
			wantCode(t, err, tt.code)
		})
	}

	// Another namespace sees no run.
	other := h.clients(h.token("team-b", auth.ScopeApprove))
	_, err = other.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{RunId: run.GetId(), TaskId: "review"}))
	wantCode(t, err, connect.CodeNotFound)

	// A run whose workflow is gone (Temporal reports not found).
	h.launcher.mu.Lock()
	h.launcher.signalErr = runs.ErrNotFound
	h.launcher.mu.Unlock()
	_, err = approver.runs.Reject(ctx, connect.NewRequest(&ajsv1.RejectRequest{RunId: run.GetId(), TaskId: "review"}))
	wantCode(t, err, connect.CodeFailedPrecondition)

	_, err = approver.runs.Approve(ctx, connect.NewRequest(&ajsv1.ApproveRequest{
		RunId: run.GetId(), TaskId: "review", Comment: strings.Repeat("x", 5000),
	}))
	wantCode(t, err, connect.CodeInvalidArgument)
}

func TestGetRunUsageAndApprovals(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "a")
	run := h.start(c, "a", map[string]any{"topic": "x"})
	// Two priced attempts and one task without usage.
	for _, row := range []struct {
		task     string
		attempt  int
		status   string
		in, out  int64
		cost     any
		complete bool
		calls    any
	}{
		{"draft", 1, "failed", 1000, 200, int64(67_500_000), true, "[]"},
		{"draft", 2, "succeeded", 10, 5, nil, false, "[]"},
		{"fetch", 1, "succeeded", 0, 0, nil, true, nil},
	} {
		if _, err := h.pool.Exec(ctx, `INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status,
				input_tokens, output_tokens, cost_pusd, cost_complete, model, llm_calls, error_type)
			SELECT namespace_id, id, $2, $3, $4, $5, $6, $7, $8, 'stub-model', $9::jsonb, NULL FROM runs WHERE id = $1`,
			run.GetId(), row.task, row.attempt, row.status, row.in, row.out, row.cost, row.complete, row.calls); err != nil {
			t.Fatal(err)
		}
	}
	h.approvalRow(run.GetId(), "review", runs.ApprovalWaiting)
	h.approvalRow(run.GetId(), "publish", runs.ApprovalWaiting)
	if _, err := h.pool.Exec(ctx, `UPDATE approvals SET status = 'approved', decided_by_name = 'synthetic approver',
			decided_at = now(), request_id = 'req-synthetic-1' WHERE run_id = $1 AND task_id = 'publish'`, run.GetId()); err != nil {
		t.Fatal(err)
	}

	resp, err := c.runs.GetRun(ctx, connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	u := resp.Msg.GetUsage()
	if u.GetInputTokens() != 1010 || u.GetOutputTokens() != 205 || u.GetCostPusd() != 67_500_000 ||
		u.GetCostUsd() != "0.0000675" || u.GetCostComplete() {
		t.Fatalf("run usage %v", u)
	}
	tasks := resp.Msg.GetTaskRuns()
	if tasks[0].GetUsage().GetCostUsd() != "0.0000675" || tasks[0].GetModel() != "stub-model" {
		t.Fatalf("first attempt %v", tasks[0])
	}
	if tasks[2].GetUsage() != nil {
		t.Fatalf("task without usage %v", tasks[2])
	}
	a := resp.Msg.GetApprovals()
	byTask := map[string]*ajsv1.Approval{}
	for _, ap := range a {
		byTask[ap.GetTaskId()] = ap
	}
	if w := byTask["review"]; len(a) != 2 || w.GetStatus() != ajsv1.ApprovalStatus_APPROVAL_STATUS_WAITING ||
		w.GetMessage() != "Publish?" || w.GetRequestId() != "" {
		t.Fatalf("approvals %v", a)
	}
	// A decided approval carries the request id of the decision applied.
	if d := byTask["publish"]; d.GetStatus() != ajsv1.ApprovalStatus_APPROVAL_STATUS_APPROVED ||
		d.GetRequestId() != "req-synthetic-1" || d.GetDecidedBy() != "synthetic approver" {
		t.Fatalf("decided approval %v", d)
	}
}
