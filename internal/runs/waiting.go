package runs

import (
	"fmt"
	"time"
)

// WaitingText says what an event task is waiting for: the event's name, when
// the wait began and when it times out, as 15:04 in loc (UTC when nil). The
// CLI (local time) and the MCP server (UTC) share it.
func WaitingText(name string, started, deadline time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return fmt.Sprintf("waiting for event %s since %s, times out at %s",
		name, started.In(loc).Format("15:04"), deadline.In(loc).Format("15:04"))
}
