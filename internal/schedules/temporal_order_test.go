package schedules

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

// recordingHandle is a Temporal schedule that exists already; it records
// the calls Apply makes on it.
type recordingHandle struct {
	client.ScheduleHandle
	calls  []string
	paused bool
}

func (h *recordingHandle) Pause(context.Context, client.SchedulePauseOptions) error {
	h.calls = append(h.calls, "pause")
	h.paused = true
	return nil
}

func (h *recordingHandle) Unpause(context.Context, client.ScheduleUnpauseOptions) error {
	h.calls = append(h.calls, "unpause")
	h.paused = false
	return nil
}

func (h *recordingHandle) Update(_ context.Context, o client.ScheduleUpdateOptions) error {
	h.calls = append(h.calls, "update")
	in := client.ScheduleUpdateInput{Description: client.ScheduleDescription{
		Schedule: client.Schedule{State: &client.ScheduleState{Paused: h.paused}},
	}}
	u, err := o.DoUpdate(in)
	if err != nil {
		return err
	}
	h.paused = u.Schedule.State.Paused
	return nil
}

func (h *recordingHandle) Describe(context.Context) (*client.ScheduleDescription, error) {
	h.calls = append(h.calls, "describe")
	return &client.ScheduleDescription{Schedule: client.Schedule{State: &client.ScheduleState{Paused: h.paused}}}, nil
}

type recordingClient struct {
	client.ScheduleClient
	h *recordingHandle
}

func (c *recordingClient) Create(context.Context, client.ScheduleOptions) (client.ScheduleHandle, error) {
	c.h.calls = append(c.h.calls, "create")
	return nil, temporal.ErrScheduleAlreadyRunning
}

func (c *recordingClient) GetHandle(context.Context, string) client.ScheduleHandle { return c.h }

// Applying a paused state to a running schedule pauses it before the new
// spec goes in, so the new spec can never fire in between.
func TestApplyPausesBeforeUpdate(t *testing.T) {
	tests := []struct {
		name      string
		wasPaused bool
		paused    bool
		want      []string
	}{
		{"pause a running schedule", false, true, []string{"create", "pause", "update", "describe"}},
		{"stay paused", true, true, []string{"create", "pause", "update", "describe"}},
		{"stay running", false, false, []string{"create", "update", "describe"}},
		{"resume", true, false, []string{"create", "update", "describe"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &recordingHandle{paused: tt.wasPaused}
			s := &TemporalScheduler{client: &recordingClient{h: h}, taskQueue: "orch-test"}
			w := Wanted{
				ScheduleID: "ajs-test", NamespaceID: uuid.New(), JobVersionID: uuid.New(),
				Cron: "0 2 * * *", Timezone: "UTC", Overlap: OverlapSkip, Paused: tt.paused, Note: "n",
			}
			if err := s.Apply(context.Background(), w); err != nil {
				t.Fatalf("apply: %v", err)
			}
			if !slices.Equal(h.calls, tt.want) {
				t.Fatalf("calls = %v, want %v", h.calls, tt.want)
			}
			if h.paused != tt.paused {
				t.Fatalf("paused = %v, want %v", h.paused, tt.paused)
			}
		})
	}
}
