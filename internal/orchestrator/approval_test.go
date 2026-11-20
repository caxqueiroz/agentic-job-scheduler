package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

const reviewer = "00000000-0000-4000-8000-0000000000aa"

// approvalJob is: review (approval) -> publish when approved,
// notify when rejected.
func approvalJob(wait time.Duration, cfg map[string]any) *ajsv1.JobSpec {
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["message"] = "Publish this synthetic draft?"
	config, err := structpb.NewStruct(cfg)
	if err != nil {
		panic(err)
	}
	review := &ajsv1.TaskSpec{
		Id: "review", Kind: ajsv1.TaskKind_TASK_KIND_APPROVAL, Config: config,
		Outputs: []*ajsv1.TaskOutput{{Name: "approved"}, {Name: "comment"}},
	}
	if wait > 0 {
		review.Timeouts = &ajsv1.Timeouts{ApprovalWait: durationpb.New(wait)}
	}
	return spec("approval", []*ajsv1.TaskSpec{
		review,
		pyTask("publish", fromOutput("comment", "review", "comment")),
		pyTask("notify", fromOutput("comment", "review", "comment")),
	},
		condEdge("review", "publish", "approved", ajsv1.ConditionOp_CONDITION_OP_IS_TRUE, nil),
		condEdge("review", "notify", "approved", ajsv1.ConditionOp_CONDITION_OP_IS_FALSE, nil),
	)
}

func decision(requestID, task, d, comment string) runs.ApprovalSignal {
	return runs.ApprovalSignal{
		RequestID: requestID, TaskID: task, Decision: d, Comment: comment,
		DecidedBy:   runs.Decider{TokenID: reviewer, Name: "synthetic-reviewer"},
		SubmittedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func (h *harness) signalAt(d time.Duration, sigs ...runs.ApprovalSignal) {
	h.env.RegisterDelayedCallback(func() {
		for _, s := range sigs {
			h.env.SignalWorkflow(runs.ApprovalSignalName, s)
		}
	}, d)
}

func reviewOutputs(t *testing.T, h *harness) map[string]any {
	t.Helper()
	rows := h.store.attemptRows("review")
	if len(rows) != 1 || rows[0].Status != taskSucceeded {
		t.Fatalf("review rows %+v", rows)
	}
	return decodeJSON(t, rows[0].Outputs)
}

func decodeJSON(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestApprovalGranted(t *testing.T) {
	h := newHarness(t, approvalJob(0, nil), nil)
	h.signalAt(time.Hour, decision("r1", "review", runs.DecisionApprove, "ship it"))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{"review#1": "succeeded", "publish#1": "succeeded", "notify#1": "skipped"})
	out := reviewOutputs(t, h)
	if out["approved"] != true || out["comment"] != "ship it" || out["decided_by"] != "synthetic-reviewer" {
		t.Fatalf("outputs %v", out)
	}
	if pub := h.calls.of("publish"); len(pub) != 1 || pub[0].Args["comment"] != "ship it" {
		t.Fatalf("publish calls %+v", pub)
	}
	a := h.store.approval("review")
	if a.Status != runs.ApprovalApproved || a.DecidedByTokenID == nil || a.DecidedByTokenID.String() != reviewer ||
		a.DecidedByName.String != "synthetic-reviewer" || a.RequestID.String != "r1" || a.Comment.String != "ship it" {
		t.Fatalf("approval row %+v", a)
	}
	// Decided an hour (workflow time) after the request.
	if got := a.DecidedAt.Time.Sub(a.RequestedAt); got != time.Hour {
		t.Fatalf("decided after %v", got)
	}
	if a.Message != "Publish this synthetic draft?" || a.OnTimeout != runs.DecisionReject || a.ExpiresAt.Valid {
		t.Fatalf("approval request %+v", a)
	}
	if got := strings.Join(h.store.approvalLog, ","); got != "review=waiting,review=approved" {
		t.Fatalf("approval writes %s", got)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestApprovalRejected(t *testing.T) {
	h := newHarness(t, approvalJob(24*time.Hour, nil), nil)
	h.signalAt(time.Minute, decision("r1", "review", runs.DecisionReject, "needs work"))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	wantRows(t, h, map[string]string{"review#1": "succeeded", "publish#1": "skipped", "notify#1": "succeeded"})
	if out := reviewOutputs(t, h); out["approved"] != false || out["comment"] != "needs work" {
		t.Fatalf("outputs %v", out)
	}
	if a := h.store.approval("review"); a.Status != runs.ApprovalRejected || !a.ExpiresAt.Valid {
		t.Fatalf("approval row %+v", a)
	}
	wantFinal(t, h, runs.StatusSucceeded, "")
}

func TestApprovalTimesOut(t *testing.T) {
	for _, tt := range []struct {
		name      string
		cfg       map[string]any
		approved  bool
		ran, skip string
	}{
		{"default reject", nil, false, "notify", "publish"},
		{"approve on timeout", map[string]any{"on_timeout": "approve"}, true, "publish", "notify"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, approvalJob(2*time.Hour, tt.cfg), nil)
			// A decision after the timeout is ignored.
			h.signalAt(3*time.Hour, decision("late", "review", runs.DecisionApprove, "too late"))
			if _, err := h.run(); err != nil {
				t.Fatal(err)
			}
			wantRows(t, h, map[string]string{"review#1": "succeeded", tt.ran + "#1": "succeeded", tt.skip + "#1": "skipped"})
			out := reviewOutputs(t, h)
			if out["approved"] != tt.approved || out["decided_by"] != decidedByTimeout || out["comment"] != "" {
				t.Fatalf("outputs %v", out)
			}
			a := h.store.approval("review")
			if a.Status != runs.ApprovalTimedOut || a.DecidedByTokenID != nil || a.DecidedByName.Valid {
				t.Fatalf("approval row %+v", a)
			}
			if got := a.DecidedAt.Time.Sub(a.RequestedAt); got != 2*time.Hour {
				t.Fatalf("timed out after %v", got)
			}
		})
	}
}

// Two decisions delivered together: the first wins, the second and a
// duplicate of the first are ignored.
func TestApprovalFirstDecisionWins(t *testing.T) {
	h := newHarness(t, approvalJob(0, nil), nil)
	h.signalAt(time.Minute,
		decision("r1", "review", runs.DecisionReject, "no"),
		decision("r2", "review", runs.DecisionApprove, "yes"),
	)
	h.signalAt(2*time.Minute, decision("r1", "review", runs.DecisionApprove, "replayed"))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if out := reviewOutputs(t, h); out["approved"] != false || out["comment"] != "no" {
		t.Fatalf("outputs %v", out)
	}
	if a := h.store.approval("review"); a.Status != runs.ApprovalRejected || a.RequestID.String != "r1" {
		t.Fatalf("approval row %+v", a)
	}
	wantRows(t, h, map[string]string{"review#1": "succeeded", "publish#1": "skipped", "notify#1": "succeeded"})
}

// A decision delivered just before the timeout wins over it. (When both land
// in the same workflow task, addApprovalCases drains the signal channel
// before applying the timeout; the test environment always delivers a timer
// and a callback at the same instant in separate workflow tasks, so that case
// is covered by the drain, not by this test.)
func TestApprovalDecisionJustBeforeTimeout(t *testing.T) {
	h := newHarness(t, approvalJob(time.Hour, nil), nil)
	h.signalAt(time.Hour-time.Millisecond, decision("r1", "review", runs.DecisionApprove, "just in time"))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if a := h.store.approval("review"); a.Status != runs.ApprovalApproved {
		t.Fatalf("approval row %+v", a)
	}
}

func TestApprovalIgnoresUnknownAndMalformedDecisions(t *testing.T) {
	h := newHarness(t, approvalJob(0, nil), nil)
	h.signalAt(time.Minute,
		decision("r1", "publish", runs.DecisionApprove, ""), // not an approval task
		decision("r2", "nope", runs.DecisionApprove, ""),
		decision("r3", "review", "maybe", ""),
	)
	h.signalAt(2*time.Minute, decision("r4", "review", runs.DecisionApprove, ""))
	if _, err := h.run(); err != nil {
		t.Fatal(err)
	}
	if a := h.store.approval("review"); a.Status != runs.ApprovalApproved || a.RequestID.String != "r4" {
		t.Fatalf("approval row %+v", a)
	}
}

func TestCancelWhileWaitingForApproval(t *testing.T) {
	h := newHarness(t, approvalJob(24*time.Hour, nil), nil)
	h.env.RegisterDelayedCallback(h.env.CancelWorkflow, time.Hour)
	h.signalAt(2*time.Hour, decision("r1", "review", runs.DecisionApprove, ""))
	if _, err := h.run(); err == nil {
		t.Fatal("want cancelled")
	}
	wantRows(t, h, map[string]string{"review#1": "cancelled", "publish#1": "skipped", "notify#1": "skipped"})
	if a := h.store.approval("review"); a.Status != runs.ApprovalCancelled || a.DecidedByTokenID != nil {
		t.Fatalf("approval row %+v", a)
	}
	wantFinal(t, h, runs.StatusCancelled, "")
}

func TestRunTimeoutWhileWaitingForApproval(t *testing.T) {
	s := approvalJob(0, nil)
	s.RunTimeout = durationpb.New(30 * time.Minute)
	h := newHarness(t, s, nil)
	if _, err := h.run(); err == nil {
		t.Fatal("want failure")
	}
	if a := h.store.approval("review"); a.Status != runs.ApprovalCancelled {
		t.Fatalf("approval row %+v", a)
	}
	wantFinal(t, h, runs.StatusFailed, "run timed out")
}

func TestApprovalConfigErrors(t *testing.T) {
	t.Run("fan-out", func(t *testing.T) {
		s := approvalJob(0, nil)
		s.Tasks = append([]*ajsv1.TaskSpec{pyTask("list", withOutputs("items"))}, s.Tasks...)
		s.Edges = append(s.Edges, edge("list", "review"))
		s.Tasks[1].Inputs = map[string]*ajsv1.InputBinding{}
		fanOutOver("list", "items", "item", 0)(s.Tasks[1])
		h := newHarness(t, s, map[string]taskFunc{"list": succeed(map[string]any{"items": []any{1, 2}})})
		if _, err := h.run(); err == nil {
			t.Fatal("want failure")
		}
		wantFinal(t, h, runs.StatusFailed, "cannot fan out")
	})
	t.Run("bad on_timeout", func(t *testing.T) {
		h := newHarness(t, approvalJob(time.Hour, map[string]any{"on_timeout": "shrug"}), nil)
		if _, err := h.run(); err == nil {
			t.Fatal("want failure")
		}
		wantFinal(t, h, runs.StatusFailed, "on_timeout")
	})
}
