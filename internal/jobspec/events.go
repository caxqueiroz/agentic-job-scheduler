package jobspec

import (
	"fmt"
	"regexp"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// EventNameRE is the form of an event name.
var EventNameRE = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")

// MaxAcceptSince is the longest look-back an event task may ask for.
const MaxAcceptSince = 480 * time.Hour

// EventConfig is the settings of an event task.
type EventConfig struct {
	Name string
	// AcceptSince is how far before the task starts an event still counts.
	AcceptSince time.Duration
	// Timeout is how long the task waits for its event.
	Timeout time.Duration
}

// EventTaskConfig reads and checks the config of an event task: its name
// and accept_since. Timeout is filled from the task's timeouts as it is;
// CheckEventTasks refuses a missing one.
func EventTaskConfig(t *ajsv1.TaskSpec) (EventConfig, error) {
	fields := t.GetConfig().GetFields()
	name := fields["name"].GetStringValue()
	if !EventNameRE.MatchString(name) {
		return EventConfig{}, fmt.Errorf("event name %q must match %s", name, EventNameRE)
	}
	cfg := EventConfig{Name: name}
	if v, ok := fields["accept_since"]; ok {
		str, isString := v.GetKind().(*structpb.Value_StringValue)
		if !isString {
			return EventConfig{}, fmt.Errorf("accept_since must be a duration such as \"432000s\"")
		}
		s := str.StringValue
		d, err := time.ParseDuration(s)
		if err != nil {
			return EventConfig{}, fmt.Errorf("accept_since %q is not a duration: %w", s, err)
		}
		switch {
		case d < 0:
			return EventConfig{}, fmt.Errorf("accept_since must not be negative")
		case d > MaxAcceptSince:
			return EventConfig{}, fmt.Errorf("accept_since must be at most %d days", int(MaxAcceptSince/(24*time.Hour)))
		}
		cfg.AcceptSince = d
	}
	if w := t.GetTimeouts().GetEventWait(); w != nil {
		cfg.Timeout = w.AsDuration()
	}
	return cfg, nil
}

// CheckEventTasks refuses event tasks the workflow could not run: a bad
// name, no timeout, an accept_since out of range, or a setting that event
// tasks do not take. Errors name the task.
func CheckEventTasks(spec *ajsv1.JobSpec) error {
	for _, t := range spec.GetTasks() {
		if err := checkEventTask(t); err != nil {
			return fmt.Errorf("task %q: %w", t.GetId(), err)
		}
	}
	return nil
}

func checkEventTask(t *ajsv1.TaskSpec) error {
	if t.GetKind() != ajsv1.TaskKind_TASK_KIND_EVENT {
		if t.GetTimeouts().GetEventWait() != nil {
			return fmt.Errorf("only event tasks have an event wait")
		}
		return nil
	}
	cfg, err := EventTaskConfig(t)
	if err != nil {
		return err
	}
	switch {
	case cfg.Timeout <= 0:
		return fmt.Errorf("an event task needs a timeout")
	case t.GetFanOut() != nil:
		return fmt.Errorf("an event task cannot fan out")
	case t.GetRetry() != nil:
		return fmt.Errorf("event tasks are not retried; remove retries")
	case t.GetOptional():
		return fmt.Errorf("event tasks cannot be optional")
	case t.GetTimeouts().GetStartToClose() != nil || t.GetTimeouts().GetHeartbeat() != nil:
		return fmt.Errorf("event tasks take a timeout, not start_to_close or heartbeat")
	}
	return nil
}
