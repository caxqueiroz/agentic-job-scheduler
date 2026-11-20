package schedules

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
)

// validCrons are accepted by ValidateCron and by the SDK
// (test_valid_cron_expressions in sdk/python/tests/test_validation.py).
var validCrons = []string{
	"*/15 * * * *",
	"0 0 1 JAN,jul *",
	"0 9-17/2 * * MON-FRI",
	"0 0 * * 0,7",
	"5/10 * * * *",
	"59 23 31 12 6",
	"* * * * *",
	"0 6 * * MON-FRI",
	"*/15 0-23/2 1,15,31 JAN-jun/2 0-7",
	"59 23 31 12 7",
	"0 0 1 1 SUN",
	"5-5 * * dec sat",
	"0 0 29 2 *",
}

func TestValidateCron(t *testing.T) {
	for _, expr := range validCrons {
		t.Run("valid "+expr, func(t *testing.T) {
			if _, err := ValidateCron(expr); err != nil {
				t.Fatalf("ValidateCron(%q): %v", expr, err)
			}
		})
	}
	if got, err := ValidateCron("  0\t6 *  * * "); err != nil || got != "0 6 * * *" {
		t.Fatalf("normalized = %q, %v", got, err)
	}

	// The same cases as JOB_CASES in sdk/python/tests/test_validation.py,
	// plus out-of-range values in every field.
	invalid := []struct {
		expr, want string
	}{
		{"0 * * *", "must have 5 fields"},
		{"0 * * * * *", "must have 5 fields"},
		{"", "must have 5 fields"},
		{"60 * * * *", "minute field \"60\": 60 is out of range 0-59"},
		{"99 99 * * *", "hour field \"99\": 99 is out of range 0-23"},
		{"0 0 0 * *", "day of month field \"0\": 0 is out of range 1-31"},
		{"0 0 32 * *", "32 is out of range 1-31"},
		{"0 0 1 13 *", "month field \"13\": 13 is out of range 1-12"},
		{"0 0 * * 8", "8 is out of range 0-7"},
		{"0 5-2 * * *", "range \"5-2\" starts after it ends"},
		{"0 0 * DEC-JAN *", "starts after it ends"},
		{"*/0 * * * *", "step \"0\" must be a whole number of at least 1"},
		{"*/x * * * *", "step \"x\" must be"},
		{"*/ * * * *", "step \"\" must be"},
		{"0 0 1 FOO *", "\"FOO\" is not a number"},
		{"0 0 * * MONDAY", "\"MONDAY\" is not a number"},
		{"0 0 * MON *", "\"MON\" is not a number"}, // day names are not months
		{"1,,2 * * * *", "empty list item"},
		{"-1 * * * *", "\"\" is not a number"},
		{"1- * * * *", "\"\" is not a number"},
		{"? * * * *", "\"?\" is not a number"},
		{"@daily * * * *", "is not a number"},
		{"0 0 * * $(x)", "is not a number"},
		{"999999999999 * * * *", "is not a number"},
	}
	for _, tt := range invalid {
		t.Run("invalid "+tt.expr, func(t *testing.T) {
			_, err := ValidateCron(tt.expr)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ValidateCron(%q) = %v, want an error containing %q", tt.expr, err, tt.want)
			}
		})
	}
}

// Every expression ValidateCron accepts is accepted by Temporal, so a valid
// deploy never leaves a schedule that cannot sync.
func TestTemporalAcceptsValidCrons(t *testing.T) {
	c := testtemporal.Client(t)
	s := NewTemporalScheduler(c, "orch-test")
	for _, expr := range validCrons {
		t.Run(expr, func(t *testing.T) {
			cron, err := ValidateCron(expr)
			if err != nil {
				t.Fatal(err)
			}
			w := Wanted{ScheduleID: "ajs-test-" + uuid.NewString(), NamespaceID: uuid.New(), JobVersionID: uuid.New(),
				Cron: cron, Timezone: "UTC", Overlap: OverlapSkip, Paused: true}
			if err := s.Apply(context.Background(), w); err != nil {
				t.Fatalf("Temporal refused %q: %v", expr, err)
			}
			if err := s.Delete(context.Background(), w.ScheduleID); err != nil {
				t.Fatal(err)
			}
		})
	}
}
