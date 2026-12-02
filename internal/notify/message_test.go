package notify

import (
	"testing"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

func TestRunMessageText(t *testing.T) {
	due := time.Date(2026, 11, 30, 7, 0, 0, 0, time.UTC)
	base := RunMessage{Job: "nightly", RunID: "r-1", DueAt: &due, LateAt: &due, Now: due.Add(40 * time.Minute)}
	finished := due.Add(2*time.Hour + 5*time.Minute)

	tests := []struct {
		name  string
		mod   func(m *RunMessage)
		uiURL string
		want  string
	}{
		{"late running", func(m *RunMessage) { m.Event = EventRunLate }, "",
			"Run late: nightly is still running past its due time 2026-11-30 07:00 UTC (late by 40 min). Run r-1."},
		{"late running with link", func(m *RunMessage) { m.Event = EventRunLate }, "https://ui.test",
			"Run late: nightly is still running past its due time 2026-11-30 07:00 UTC (late by 40 min). Run r-1. <https://ui.test/runs/r-1|Open run>"},
		{"late finished", func(m *RunMessage) { m.Event = EventRunLate; m.FinishedAt = &finished }, "",
			"Run late: nightly finished late by 2 h 5 min. Run r-1."},
		{"late finished with link", func(m *RunMessage) { m.Event = EventRunLate; m.FinishedAt = &finished }, "https://ui.test",
			"Run late: nightly finished late by 2 h 5 min. Run r-1. <https://ui.test/runs/r-1|Open run>"},
		{"failed", func(m *RunMessage) { m.Event = EventRunFailed }, "",
			"Run failed: nightly failed. Run r-1."},
		{"failed with link", func(m *RunMessage) { m.Event = EventRunFailed }, "https://ui.test",
			"Run failed: nightly failed. Run r-1. <https://ui.test/runs/r-1|Open run>"},
		{"failed waited event", func(m *RunMessage) { m.Event = EventRunFailed; m.WaitedEvent = "ready" }, "",
			"Run failed: nightly failed: event ready not received. Run r-1."},
		{"failed waited event with link", func(m *RunMessage) { m.Event = EventRunFailed; m.WaitedEvent = "ready" }, "https://ui.test",
			"Run failed: nightly failed: event ready not received. Run r-1. <https://ui.test/runs/r-1|Open run>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := base
			tt.mod(&m)
			if got := m.Text(tt.uiURL); got != tt.want {
				t.Errorf("Text() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCalendarMessageText(t *testing.T) {
	d := calendar.Date{Year: 2026, Month: time.December, Day: 31}
	tests := []struct {
		name string
		m    CalendarMessage
		want string
	}{
		{"ending", CalendarMessage{Calendar: "de", HolidaysThrough: &d},
			"Calendar de: holidays end 2026-12-31; runs after that ignore holidays."},
		{"none", CalendarMessage{Calendar: "de"},
			"Calendar de has no holidays entered; runs ignore holidays."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.m.Text(); got != tt.want {
				t.Errorf("Text() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMessageEscapesNames(t *testing.T) {
	due := time.Date(2026, 11, 30, 7, 0, 0, 0, time.UTC)
	got := RunMessage{Event: EventRunFailed, Job: "a<b>&c", RunID: "r", DueAt: &due}.Text("")
	if want := "Run failed: a&lt;b&gt;&amp;c failed. Run r."; got != want {
		t.Errorf("run text = %q, want %q", got, want)
	}
	if got := (CalendarMessage{Calendar: "a<b>&c"}).Text(); got != "Calendar a&lt;b&gt;&amp;c has no holidays entered; runs ignore holidays." {
		t.Errorf("calendar text = %q", got)
	}
}

func TestTestMessage(t *testing.T) {
	if got, want := TestMessage("prod"), "Test alert from ajs: Slack alerts for namespace prod are set up."; got != want {
		t.Errorf("TestMessage = %q, want %q", got, want)
	}
}

func TestParseEvent(t *testing.T) {
	for _, e := range AllEvents {
		got, err := ParseEvent(string(e))
		if err != nil || got != e {
			t.Errorf("ParseEvent(%q) = %q, %v", e, got, err)
		}
	}
	for _, bad := range []string{"", "test", "RUN_LATE", "other"} {
		if _, err := ParseEvent(bad); err == nil {
			t.Errorf("ParseEvent(%q) accepted", bad)
		}
	}
}
