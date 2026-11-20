package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/mcpserver"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/tokens"
)

// TestApproveReject submits decisions on waiting approval steps with an
// approve-only test token and checks who is recorded as the decider.
func TestApproveReject(t *testing.T) {
	h := newHarness(t)
	h.deploy(h.token("team-a", auth.ScopeAdmin), "digest")
	var started mcpserver.RunOutput
	mustOK(t, call(t, h.session(h.token("team-a", auth.ScopeRun)), mcpserver.ToolStartRun,
		map[string]any{"job_name": "digest", "inputs": map[string]any{"topic": "a"}}, &started), "start_run")
	runID := started.Run.RunID
	h.approval("team-a", runID, "review", "waiting", "", "")
	h.approval("team-a", runID, "publish", "waiting", "", "")
	h.approval("team-a", runID, "done", "approved", "release-bot", "fine")

	tok, secret, err := tokens.Bootstrap(context.Background(), h.pool, "team-a", "review-agent", []auth.Scope{auth.ScopeApprove})
	if err != nil {
		t.Fatal(err)
	}
	approver := h.session(secret)

	// Refusals first, so no signal is sent for them.
	for _, tc := range []struct {
		name string
		cs   *mcp.ClientSession
		tool string
		args map[string]any
		want mcpserver.Code
	}{
		{"read cannot approve", h.session(h.token("team-a", auth.ScopeRead)), mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodePermissionDenied},
		{"run cannot reject", h.session(h.token("team-a", auth.ScopeRun)), mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "review", "reason": "no"}, mcpserver.CodePermissionDenied},
		{"other namespace", h.session(h.token("team-b", auth.ScopeApprove)), mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review"}, mcpserver.CodeNotFound},
		{"unknown approval task", approver, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "fetch"}, mcpserver.CodeNotFound},
		{"unknown run", approver, mcpserver.ToolReject, map[string]any{"run_id": "0b7e7c1e-9a49-4f7e-8a4b-3f0c6f2a9d11", "task_id": "review", "reason": "no"}, mcpserver.CodeNotFound},
		{"already decided", approver, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "done"}, mcpserver.CodeFailedPrecondition},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, tc.cs, tc.tool, tc.args, nil), tc.want, tc.tool)
		})
	}
	if sent := h.launcher.sent(); len(sent) != 0 {
		t.Fatalf("refused calls sent signals: %+v", sent)
	}

	var approved, rejected mcpserver.DecisionOutput
	mustOK(t, call(t, approver, mcpserver.ToolApprove, map[string]any{"run_id": runID, "task_id": "review", "comment": "numbers match"}, &approved), "approve")
	mustOK(t, call(t, approver, mcpserver.ToolReject, map[string]any{"run_id": runID, "task_id": "publish", "reason": "wrong audience"}, &rejected), "reject")
	if approved.RunID != runID || approved.TaskID != "review" || approved.Decision != "approve" || approved.RequestID == "" || approved.SubmittedAt == "" {
		t.Fatalf("approve = %+v", approved)
	}
	if rejected.TaskID != "publish" || rejected.Decision != "reject" || rejected.RequestID == "" || rejected.RequestID == approved.RequestID {
		t.Fatalf("reject = %+v", rejected)
	}

	sent := h.launcher.sent()
	if len(sent) != 2 {
		t.Fatalf("signals = %+v", sent)
	}
	for i, want := range []struct{ task, decision, comment, requestID string }{
		{"review", "approve", "numbers match", approved.RequestID},
		{"publish", "reject", "wrong audience", rejected.RequestID},
	} {
		s := sent[i]
		if s.TaskID != want.task || s.Decision != want.decision || s.Comment != want.comment || s.RequestID != want.requestID {
			t.Errorf("signal %d = %+v, want %+v", i, s, want)
		}
		if s.DecidedBy.TokenID != tok.ID.String() || s.DecidedBy.Name != "review-agent" {
			t.Errorf("signal %d decided by %+v, want token %s review-agent", i, s.DecidedBy, tok.ID)
		}
	}

	// get_run shows the approval steps and who decided the recorded one.
	var got mcpserver.GetRunOutput
	mustOK(t, call(t, h.session(h.token("team-a", auth.ScopeRead)), mcpserver.ToolGetRun, map[string]any{"run_id": runID}, &got), "get_run")
	byTask := map[string]mcpserver.Approval{}
	for _, a := range got.Approvals {
		byTask[a.TaskID] = a
	}
	if len(byTask) != 3 || byTask["review"].Status != "waiting" || byTask["review"].Message == "" || byTask["review"].OnTimeout != "reject" {
		t.Fatalf("approvals = %+v", got.Approvals)
	}
	if d := byTask["done"]; d.Status != "approved" || d.DecidedBy != "release-bot" || d.DecidedByTokenID == "" || d.DecidedAt == "" || d.Comment != "fine" {
		t.Fatalf("decided approval = %+v", d)
	}
}
