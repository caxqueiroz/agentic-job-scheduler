package jobspec_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
)

func TestCheckLateAfter(t *testing.T) {
	dur := durationpb.New
	tests := []struct {
		name string
		late *durationpb.Duration
		run  *durationpb.Duration
		want string
	}{
		{name: "unset"},
		{name: "two hours", late: dur(2 * time.Hour)},
		{name: "zero", late: dur(0), want: "late_after must be positive"},
		{name: "negative", late: dur(-time.Second), want: "late_after must be positive"},
		{name: "longer than run timeout", late: dur(3 * time.Hour), run: dur(2 * time.Hour),
			want: "late_after (3h) must be shorter than run_timeout (2h)"},
		{name: "equal to run timeout", late: dur(2 * time.Hour), run: dur(2 * time.Hour),
			want: "late_after (2h) must be shorter than run_timeout (2h)"},
		{name: "shorter than run timeout", late: dur(90 * time.Minute), run: dur(2 * time.Hour)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := jobspec.CheckLateAfter(&ajsv1.JobSpec{LateAfter: tt.late, RunTimeout: tt.run})
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("err = %v, want nil", err)
			case tt.want != "" && (err == nil || err.Error() != tt.want):
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestShortDuration(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want string
	}{
		{10 * time.Hour, "10h"},
		{90 * time.Minute, "1h30m"},
		{45 * time.Minute, "45m"},
		{30 * time.Second, "30s"},
		{time.Hour + 30*time.Second, "1h0m30s"},
		{10 * time.Minute, "10m"},
		{1500 * time.Millisecond, "1.5s"},
	} {
		if got := jobspec.ShortDuration(tt.d); got != tt.want {
			t.Errorf("ShortDuration(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
}
