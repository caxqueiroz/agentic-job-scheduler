package jobspec

import (
	"errors"
	"fmt"
	"strings"
	"time"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// CheckLateAfter refuses a late_after that is not positive, or that is not
// shorter than run_timeout (the run would fail by timeout before it could be
// late). It returns nil when late_after is unset. The Python SDK words these
// problems the same way.
func CheckLateAfter(spec *ajsv1.JobSpec) error {
	if spec.GetLateAfter() == nil {
		return nil
	}
	late := spec.GetLateAfter().AsDuration()
	if late <= 0 {
		return errors.New("late_after must be positive")
	}
	if spec.GetRunTimeout() != nil {
		if timeout := spec.GetRunTimeout().AsDuration(); late >= timeout {
			return fmt.Errorf("late_after (%s) must be shorter than run_timeout (%s)",
				ShortDuration(late), ShortDuration(timeout))
		}
	}
	return nil
}

// ShortDuration is d.String() without trailing zero units: 10h, 1h30m,
// 45m, 30s, 1h0m30s.
func ShortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
