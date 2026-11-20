package api_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// Synthetic data only.
func TestGetRunTaskInputs(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deployPipeline(c, "digest")
	run := h.start(c, "digest", map[string]any{"topic": "cats"})
	h.index(run.GetId(), "failed", "task summarize failed",
		attemptRow{task: "fetch", item: -1, attempt: 1, status: "succeeded"},
		attemptRow{task: "summarize", item: -1, attempt: 1, status: "failed", err: "boom",
			inputs: `{"text": "hello", "api_key": "synthetic-attempt-key"}`},
		attemptRow{task: "summarize", item: -1, attempt: 2, status: "failed", err: "boom",
			inputs: `{"text": "hello again", "note": "Bearer synthetic-bearer-value", "nested": {"password": "synthetic-password"}}`},
		attemptRow{task: "summarize_null", item: -1, attempt: 1, status: "failed", err: "boom", inputs: `null`},
	)

	resp, err := c.runs.GetRun(context.Background(), connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	byAttempt := map[string]*ajsv1.TaskRun{}
	for _, tr := range resp.Msg.GetTaskRuns() {
		byAttempt[fmt.Sprintf("%s#%d", tr.GetTaskId(), tr.GetAttempt())] = tr
	}

	tests := []struct {
		row  string
		want map[string]any // nil: no inputs recorded
	}{
		{"fetch#1", nil},
		{"summarize#1", map[string]any{"text": "hello", "api_key": "[redacted]"}},
		{"summarize#2", map[string]any{"text": "hello again", "note": "[redacted]", "nested": map[string]any{"password": "[redacted]"}}},
		{"summarize_null#1", nil},
	}
	for _, tt := range tests {
		t.Run(tt.row, func(t *testing.T) {
			tr, ok := byAttempt[tt.row]
			if !ok {
				t.Fatalf("no task run %s in %v", tt.row, resp.Msg.GetTaskRuns())
			}
			if tt.want == nil {
				if tr.GetInputs() != nil {
					t.Fatalf("inputs = %v, want none", tr.GetInputs())
				}
				return
			}
			got := tr.GetInputs().AsMap()
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("inputs = %v, want %v", got, tt.want)
			}
		})
	}
	text := resp.Msg.String()
	for _, secret := range []string{"synthetic-attempt-key", "synthetic-bearer-value", "synthetic-password"} {
		if strings.Contains(text, secret) {
			t.Errorf("GetRun holds %q", secret)
		}
	}

	// A read token from another namespace sees nothing of the run.
	other := h.clients(h.token("team-b", auth.ScopeRead))
	got, err := other.runs.GetRun(context.Background(), connect.NewRequest(&ajsv1.GetRunRequest{RunId: run.GetId()}))
	wantCode(t, err, connect.CodeNotFound)
	if got != nil {
		t.Fatalf("other namespace got %v", got.Msg)
	}
}
