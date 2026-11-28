package mcpserver

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

func TestRunFromProtoTrigger(t *testing.T) {
	tests := []struct {
		trigger ajsv1.RunTrigger
		want    string
	}{
		{ajsv1.RunTrigger_RUN_TRIGGER_UNSPECIFIED, ""},
		{ajsv1.RunTrigger_RUN_TRIGGER_SCHEDULE, "schedule"},
		{ajsv1.RunTrigger_RUN_TRIGGER_AGENT, "agent"},
	}
	for _, tt := range tests {
		if got := runFromProto(&ajsv1.Run{Trigger: tt.trigger}).Trigger; got != tt.want {
			t.Errorf("trigger %v: got %q, want %q", tt.trigger, got, tt.want)
		}
	}
}

func TestTaskRunFromProto(t *testing.T) {
	outputs, err := structpb.NewStruct(map[string]any{"summary": "synthetic", "notes": 3.0})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   *ajsv1.TaskRun
		want TaskRun
	}{
		{
			name: "llm attempt with outputs and usage",
			in: &ajsv1.TaskRun{
				TaskId: "summary", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
				Outputs: outputs, Model: "stub-model",
				Usage: &ajsv1.Usage{InputTokens: 10, OutputTokens: 2, CostPusd: 60_000_000, CostUsd: "0.00006", CostComplete: true},
			},
			want: TaskRun{
				TaskID: "summary", Attempt: 1, Status: "succeeded",
				Outputs: map[string]any{"summary": "synthetic", "notes": 3.0}, Model: "stub-model",
				Usage: &Usage{InputTokens: 10, OutputTokens: 2, CostPusd: 60_000_000, CostUSD: "0.00006", CostComplete: true},
			},
		},
		{
			name: "reused attempt",
			in: &ajsv1.TaskRun{
				TaskId: "prepare", Attempt: 1, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_SUCCEEDED,
				ReusedFromRunId: "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d",
			},
			want: TaskRun{TaskID: "prepare", Attempt: 1, Status: "succeeded", ReusedFrom: "9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d"},
		},
		{
			name: "no usage is left out",
			in:   &ajsv1.TaskRun{TaskId: "fetch", Attempt: 2, Status: ajsv1.TaskRunStatus_TASK_RUN_STATUS_FAILED, Usage: &ajsv1.Usage{CostComplete: true}},
			want: TaskRun{TaskID: "fetch", Attempt: 2, Status: "failed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := taskRunFromProto(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRunFromProtoLate(t *testing.T) {
	tests := []struct {
		name     string
		in       *ajsv1.Run
		wantLate bool
		wantBy   string
	}{
		{"not late", &ajsv1.Run{}, false, ""},
		{"late running", &ajsv1.Run{LateAt: timestamppb.Now(), LateBy: durationpb.New(40*time.Minute + 20*time.Second)}, true, "40 min"},
		{"late for under a minute", &ajsv1.Run{LateAt: timestamppb.Now(), LateBy: durationpb.New(10 * time.Second)}, true, "less than a minute"},
		{"late for days", &ajsv1.Run{LateAt: timestamppb.Now(), LateBy: durationpb.New(76 * time.Hour)}, true, "3 d 4 h"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runFromProto(tt.in)
			if got.Late != tt.wantLate || got.LateBy != tt.wantBy {
				t.Fatalf("late = %v, late_by = %q; want %v, %q", got.Late, got.LateBy, tt.wantLate, tt.wantBy)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if has := strings.Contains(string(b), `"late"`); has != tt.wantLate {
				t.Fatalf("json %s: late present = %v, want %v", b, has, tt.wantLate)
			}
		})
	}
}
