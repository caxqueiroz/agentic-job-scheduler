// Package notify builds Slack alert texts and posts them to a Slack
// incoming webhook. Texts carry only job names, run IDs and times: never
// inputs, outputs, logs, error text or task names.
package notify

import (
	"fmt"
	"strings"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

// Event is a kind of alert a namespace can subscribe to.
type Event string

const (
	// EventRunLate fires when a run passes its due time.
	EventRunLate Event = "run_late"
	// EventRunFailed fires when a run fails (any trigger).
	EventRunFailed Event = "run_failed"
	// EventCoverageEnding fires when a calendar's holidays run out.
	EventCoverageEnding Event = "calendar_coverage_ending"
)

// AllEvents lists every subscribable event.
var AllEvents = []Event{EventRunLate, EventRunFailed, EventCoverageEnding}

// ParseEvent returns the event named s.
func ParseEvent(s string) (Event, error) {
	for _, e := range AllEvents {
		if string(e) == s {
			return e, nil
		}
	}
	return "", fmt.Errorf("unknown notification event %q", s)
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// RunMessage is the data of a run_late or run_failed alert. It has no field
// for error text, by design.
type RunMessage struct {
	Event       Event
	Job         string
	RunID       string
	DueAt       *time.Time
	FinishedAt  *time.Time
	LateAt      *time.Time
	WaitedEvent string
	Now         time.Time
}

// Text renders the message. A link to the run is appended when uiURL is set.
func (m RunMessage) Text(uiURL string) string {
	job := escaper.Replace(m.Job)
	var s string
	switch m.Event {
	case EventRunLate:
		if m.FinishedAt != nil {
			s = fmt.Sprintf("Run late: %s finished late by %s. Run %s.", job, runs.LateBy(m.lateFor(*m.FinishedAt)), m.RunID)
		} else {
			due := ""
			if m.DueAt != nil {
				due = m.DueAt.UTC().Format("2006-01-02 15:04")
			}
			s = fmt.Sprintf("Run late: %s is still running past its due time %s UTC (late by %s). Run %s.", job, due, runs.LateBy(m.lateFor(m.Now)), m.RunID)
		}
	case EventRunFailed:
		if m.WaitedEvent != "" {
			s = fmt.Sprintf("Run failed: %s failed: event %s not received. Run %s.", job, m.WaitedEvent, m.RunID)
		} else {
			s = fmt.Sprintf("Run failed: %s failed. Run %s.", job, m.RunID)
		}
	}
	if uiURL != "" {
		s += fmt.Sprintf(" <%s/runs/%s|Open run>", uiURL, m.RunID)
	}
	return s
}

// lateFor is end minus the late-at time, floored at zero; with no late-at
// time it is zero.
func (m RunMessage) lateFor(end time.Time) time.Duration {
	if m.LateAt == nil {
		return 0
	}
	return max(end.Sub(*m.LateAt), 0)
}

// CalendarMessage is the data of a calendar_coverage_ending alert.
type CalendarMessage struct {
	Calendar        string
	HolidaysThrough *calendar.Date
}

// Text renders the message. It has no link.
func (m CalendarMessage) Text() string {
	name := escaper.Replace(m.Calendar)
	if m.HolidaysThrough == nil {
		return fmt.Sprintf("Calendar %s has no holidays entered; runs ignore holidays.", name)
	}
	return fmt.Sprintf("Calendar %s: holidays end %s; runs after that ignore holidays.", name, m.HolidaysThrough)
}

// TestMessage is the text of the test alert.
func TestMessage(namespace string) string {
	return fmt.Sprintf("Test alert from ajs: Slack alerts for namespace %s are set up.", namespace)
}
