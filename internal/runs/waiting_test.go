package runs_test

import (
	"testing"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func TestWaitingText(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	brt := time.FixedZone("BRT", -3*3600)
	tests := []struct {
		name     string
		loc      *time.Location
		deadline time.Time
		want     string
	}{
		{"utc", time.UTC, started.Add(10 * time.Hour), "waiting for event month_end_close since 10:00, times out at 20:00"},
		{"zone", brt, started.Add(10 * time.Hour), "waiting for event month_end_close since 07:00, times out at 17:00"},
		{"next day", time.UTC, started.Add(20 * time.Hour), "waiting for event month_end_close since 10:00, times out at 06:00"},
		{"nil zone is UTC", nil, started.Add(10 * time.Hour), "waiting for event month_end_close since 10:00, times out at 20:00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := runs.WaitingText("month_end_close", started, tt.deadline, tt.loc); got != tt.want {
				t.Fatalf("WaitingText = %q, want %q", got, tt.want)
			}
		})
	}
}
