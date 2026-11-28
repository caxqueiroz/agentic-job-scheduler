package jobspec_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
)

func eventTask(t *testing.T, config map[string]any, mutate func(*ajsv1.TaskSpec)) *ajsv1.TaskSpec {
	t.Helper()
	cfg, err := structpb.NewStruct(config)
	if err != nil {
		t.Fatal(err)
	}
	task := &ajsv1.TaskSpec{
		Id:       "close",
		Kind:     ajsv1.TaskKind_TASK_KIND_EVENT,
		Config:   cfg,
		Timeouts: &ajsv1.Timeouts{EventWait: durationpb.New(10 * time.Hour)},
	}
	if mutate != nil {
		mutate(task)
	}
	return task
}

func TestCheckEventTasks(t *testing.T) {
	valid := map[string]any{"name": "month_end_close", "accept_since": "432000s"}
	tests := []struct {
		name   string
		config map[string]any
		mutate func(*ajsv1.TaskSpec)
		want   string
	}{
		{name: "valid", config: valid},
		{name: "bad name", config: map[string]any{"name": "Month"},
			want: `task "close": event name "Month" must match ^[a-z][a-z0-9_]{0,62}$`},
		{name: "no timeout", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Timeouts = nil },
			want: `task "close": an event task needs a timeout`},
		{name: "accept_since too long", config: map[string]any{"name": "m", "accept_since": "1731600s"},
			want: `task "close": accept_since must be at most 20 days`},
		{name: "accept_since negative", config: map[string]any{"name": "m", "accept_since": "-1s"},
			want: `task "close": accept_since must not be negative`},
		{name: "fan out", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.FanOut = &ajsv1.FanOut{} },
			want: `task "close": an event task cannot fan out`},
		{name: "retries", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Retry = &ajsv1.RetryPolicy{MaximumAttempts: 2} },
			want: `task "close": event tasks are not retried; remove retries`},
		{name: "optional", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Optional = true },
			want: `task "close": event tasks cannot be optional`},
		{name: "start_to_close", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Timeouts.StartToClose = durationpb.New(time.Minute) },
			want: `task "close": event tasks take a timeout, not start_to_close or heartbeat`},
		{name: "heartbeat", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Timeouts.Heartbeat = durationpb.New(time.Minute) },
			want: `task "close": event tasks take a timeout, not start_to_close or heartbeat`},
		{name: "event wait on a python task", config: valid, mutate: func(tk *ajsv1.TaskSpec) { tk.Kind = ajsv1.TaskKind_TASK_KIND_PYTHON },
			want: `task "close": only event tasks have an event wait`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := &ajsv1.JobSpec{Tasks: []*ajsv1.TaskSpec{eventTask(t, tt.config, tt.mutate)}}
			err := jobspec.CheckEventTasks(spec)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("err = %v, want nil", err)
			case tt.want != "" && (err == nil || err.Error() != tt.want):
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestEventTaskConfig(t *testing.T) {
	task := eventTask(t, map[string]any{"name": "month_end_close", "accept_since": "432000s"}, nil)
	got, err := jobspec.EventTaskConfig(task)
	if err != nil {
		t.Fatal(err)
	}
	want := jobspec.EventConfig{Name: "month_end_close", AcceptSince: 120 * time.Hour, Timeout: 10 * time.Hour}
	if got != want {
		t.Fatalf("config = %+v, want %+v", got, want)
	}
}
