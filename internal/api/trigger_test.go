package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestStartRunRecordsTrigger(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	h.deploy(c, "digest")

	tests := []struct {
		name string
		in   ajsv1.RunTrigger
		want ajsv1.RunTrigger
		code connect.Code
	}{
		{"unset means api", ajsv1.RunTrigger_RUN_TRIGGER_UNSPECIFIED, ajsv1.RunTrigger_RUN_TRIGGER_API, 0},
		{"api", ajsv1.RunTrigger_RUN_TRIGGER_API, ajsv1.RunTrigger_RUN_TRIGGER_API, 0},
		{"manual", ajsv1.RunTrigger_RUN_TRIGGER_MANUAL, ajsv1.RunTrigger_RUN_TRIGGER_MANUAL, 0},
		{"agent", ajsv1.RunTrigger_RUN_TRIGGER_AGENT, ajsv1.RunTrigger_RUN_TRIGGER_AGENT, 0},
		{"schedule refused", ajsv1.RunTrigger_RUN_TRIGGER_SCHEDULE, 0, connect.CodeInvalidArgument},
		{"webhook refused", ajsv1.RunTrigger_RUN_TRIGGER_WEBHOOK, 0, connect.CodeInvalidArgument},
		{"unknown refused", ajsv1.RunTrigger(99), 0, connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := c.runs.StartRun(context.Background(), connect.NewRequest(&ajsv1.StartRunRequest{
				JobName: "digest", Inputs: mustStruct(t, map[string]any{"topic": "x"}), Trigger: tt.in,
			}))
			if tt.code != 0 {
				wantCode(t, err, tt.code)
				return
			}
			if err != nil {
				t.Fatalf("StartRun: %v", err)
			}
			if got := resp.Msg.GetRun().GetTrigger(); got != tt.want {
				t.Errorf("trigger = %v, want %v", got, tt.want)
			}
			got, err := c.runs.GetRun(context.Background(), connect.NewRequest(&ajsv1.GetRunRequest{RunId: resp.Msg.GetRun().GetId()}))
			if err != nil {
				t.Fatalf("GetRun: %v", err)
			}
			if got.Msg.GetRun().GetTrigger() != tt.want {
				t.Errorf("stored trigger = %v, want %v", got.Msg.GetRun().GetTrigger(), tt.want)
			}
		})
	}

	// Refused starts recorded nothing: 4 runs, filterable by trigger.
	list := func(triggers ...ajsv1.RunTrigger) int {
		t.Helper()
		resp, err := c.runs.ListRuns(context.Background(), connect.NewRequest(&ajsv1.ListRunsRequest{Triggers: triggers}))
		if err != nil {
			t.Fatalf("ListRuns: %v", err)
		}
		return len(resp.Msg.GetRuns())
	}
	if n := list(); n != 4 {
		t.Errorf("runs = %d, want 4", n)
	}
	if n := list(ajsv1.RunTrigger_RUN_TRIGGER_API); n != 2 {
		t.Errorf("api runs = %d, want 2", n)
	}
	if n := list(ajsv1.RunTrigger_RUN_TRIGGER_MANUAL, ajsv1.RunTrigger_RUN_TRIGGER_AGENT); n != 2 {
		t.Errorf("manual and agent runs = %d, want 2", n)
	}
	if n := list(ajsv1.RunTrigger_RUN_TRIGGER_SCHEDULE); n != 0 {
		t.Errorf("schedule runs = %d, want 0", n)
	}
	_, err := c.runs.ListRuns(context.Background(), connect.NewRequest(&ajsv1.ListRunsRequest{Triggers: []ajsv1.RunTrigger{0}}))
	wantCode(t, err, connect.CodeInvalidArgument)
}
