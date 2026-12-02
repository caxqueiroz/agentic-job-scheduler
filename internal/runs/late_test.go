package runs_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/runs"
)

func TestLateBy(t *testing.T) {
	tests := []struct {
		in   time.Duration
		want string
	}{
		{30 * time.Second, "less than a minute"},
		{-5 * time.Second, "less than a minute"},
		{time.Minute, "1 min"},
		{40*time.Minute + 59*time.Second, "40 min"},
		{2 * time.Hour, "2 h"},
		{2*time.Hour + 5*time.Minute, "2 h 5 min"},
		{27 * time.Hour, "1 d 3 h"},
		{48 * time.Hour, "2 d"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := runs.LateBy(tt.in); got != tt.want {
				t.Fatalf("LateBy(%v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestLateDuration(t *testing.T) {
	ts := func(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
	due := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	now := due.Add(90 * time.Minute)
	tests := []struct {
		name     string
		lateAt   pgtype.Timestamptz
		finished pgtype.Timestamptz
		want     time.Duration
		ok       bool
	}{
		{"not late", pgtype.Timestamptz{}, pgtype.Timestamptz{}, 0, false},
		{"not late but finished", pgtype.Timestamptz{}, ts(now), 0, false},
		{"running", ts(due), pgtype.Timestamptz{}, 90 * time.Minute, true},
		{"finished", ts(due), ts(due.Add(20 * time.Minute)), 20 * time.Minute, true},
		{"finished before due clock skew", ts(due), ts(due.Add(-time.Second)), 0, true},
		{"running, clock behind", ts(now.Add(time.Hour)), pgtype.Timestamptz{}, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := runs.LateDuration(tt.lateAt, tt.finished, now)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("got (%v, %v), want (%v, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}
