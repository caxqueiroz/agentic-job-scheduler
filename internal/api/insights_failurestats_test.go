package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func failureStats(c clients, req *ajsv1.GetFailureStatsRequest) (*ajsv1.GetFailureStatsResponse, error) {
	resp, err := c.insights.GetFailureStats(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// seedFailureClass stores a classifier result for a run.
func (h *harness) seedFailureClass(ns string, runID uuid.UUID, class ajsv1.FailureClass) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO run_failure_classes (namespace_id, run_id, failure_class, task_id) VALUES ($1, $2, $3, '')`,
		h.namespaceUUID(ns), runID, int16(class)); err != nil {
		h.t.Fatalf("insert failure class: %v", err)
	}
}

// failureFixture is two jobs of team-a and a window [from, to).
type failureFixture struct {
	h          *harness
	c          clients
	jobA, verA uuid.UUID
	jobB, verB uuid.UUID
	from, to   time.Time
}

func newFailureFixture(t *testing.T, from, to string) *failureFixture {
	h := newHarness(t)
	f := &failureFixture{h: h, c: h.clients(h.token("team-a", auth.ScopeRead)), from: mustTime(t, from), to: mustTime(t, to)}
	f.jobA, f.verA = h.seedJobRow("team-a", "alpha")
	f.jobB, f.verB = h.seedJobRow("team-a", "beta")
	return f
}

func (f *failureFixture) get(t *testing.T, job, tz string) *ajsv1.GetFailureStatsResponse {
	t.Helper()
	r, err := failureStats(f.c, &ajsv1.GetFailureStatsRequest{JobName: job, From: timestamppb.New(f.from), To: timestamppb.New(f.to), TimeZone: tz})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type dayCell struct {
	job    string
	day    string // local date in the request zone
	failed int32
}

func dayCells(t *testing.T, r *ajsv1.GetFailureStatsResponse, tz string) []dayCell {
	t.Helper()
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	var out []dayCell
	for _, c := range r.GetByJobDay() {
		d := c.GetDay().AsTime().In(loc)
		if d.Hour() != 0 || d.Minute() != 0 {
			t.Errorf("day %v is not local midnight in %s", d, tz)
		}
		out = append(out, dayCell{c.GetJobName(), d.Format(time.DateOnly), c.GetFailed()})
	}
	return out
}

func TestFailureStatsByJobDay(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	h := f.h
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-02T01:00:00Z"))
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-02T22:00:00Z"))
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-03T10:00:00Z"))
	h.seedFailedRun("team-a", f.jobB, f.verB, "failed", "boom", mustTime(t, "2026-03-02T12:00:00Z"))
	// Succeeded and cancelled runs are not failures.
	h.seedFailedRun("team-a", f.jobA, f.verA, "succeeded", "", mustTime(t, "2026-03-02T05:00:00Z"))
	h.seedFailedRun("team-a", f.jobB, f.verB, "cancelled", "", mustTime(t, "2026-03-03T05:00:00Z"))
	// Outside the window.
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-02-28T23:59:00Z"))
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-08T00:00:00Z"))

	r := f.get(t, "", "UTC")
	want := []dayCell{{"alpha", "2026-03-02", 2}, {"alpha", "2026-03-03", 1}, {"beta", "2026-03-02", 1}}
	got := dayCells(t, r, "UTC")
	if len(got) != len(want) {
		t.Fatalf("by_job_day = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("by_job_day[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if r.GetTotal() != 4 || r.GetUnclassified() != 4 {
		t.Errorf("total/unclassified = %d/%d, want 4/4", r.GetTotal(), r.GetUnclassified())
	}
	var hourSum int32
	for _, c := range r.GetByHourOfWeek() {
		hourSum += c.GetFailed()
	}
	if hourSum != 4 {
		t.Errorf("by_hour_of_week sums to %d, want 4", hourSum)
	}
}

func TestFailureStatsHourOfWeekInZone(t *testing.T) {
	tests := []struct {
		name, tz, created   string
		wantDay             string
		wantWeekday, wantHr int32
	}{
		// 2026-03-02 is a Monday; Paris is UTC+1 in March.
		{"monday morning in Paris", "Europe/Paris", "2026-03-02T08:30:00Z", "2026-03-02", 0, 9},
		// New York springs forward at 02:00 on Sunday 2026-03-08: 07:30 UTC is 03:30 EDT.
		{"DST day in New York", "America/New_York", "2026-03-08T07:30:00Z", "2026-03-08", 6, 3},
		// Late Sunday in UTC is already Monday in Tokyo.
		{"day boundary in Tokyo", "Asia/Tokyo", "2026-03-01T20:00:00Z", "2026-03-02", 0, 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFailureFixture(t, "2026-02-25T00:00:00Z", "2026-03-12T00:00:00Z")
			f.h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, tc.created))
			r := f.get(t, "", tc.tz)
			hw := r.GetByHourOfWeek()
			if len(hw) != 1 || hw[0].GetWeekday() != tc.wantWeekday || hw[0].GetHour() != tc.wantHr || hw[0].GetFailed() != 1 {
				t.Errorf("by_hour_of_week = %v, want weekday %d hour %d", hw, tc.wantWeekday, tc.wantHr)
			}
			days := dayCells(t, r, tc.tz)
			if len(days) != 1 || days[0] != (dayCell{"alpha", tc.wantDay, 1}) {
				t.Errorf("by_job_day = %v, want alpha %s 1", days, tc.wantDay)
			}
		})
	}
}

func TestFailureStatsDSTDayStart(t *testing.T) {
	f := newFailureFixture(t, "2026-03-07T00:00:00Z", "2026-03-10T00:00:00Z")
	f.h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-08T07:30:00Z"))
	r := f.get(t, "", "America/New_York")
	if len(r.GetByJobDay()) != 1 {
		t.Fatalf("by_job_day = %v, want one cell", r.GetByJobDay())
	}
	// Midnight before the jump is still EST (UTC-5).
	if got, want := r.GetByJobDay()[0].GetDay().AsTime(), mustTime(t, "2026-03-08T05:00:00Z"); !got.Equal(want) {
		t.Errorf("day = %v, want %v", got, want)
	}
}

func TestFailureStatsByClass(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	h := f.h
	timeout := h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "slow", mustTime(t, "2026-03-02T01:00:00Z"))
	h.seedFailureClass("team-a", timeout, ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT)
	h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "boom", mustTime(t, "2026-03-02T02:00:00Z"))

	r := f.get(t, "", "")
	bc := r.GetByClass()
	if len(bc) != 1 || bc[0].GetFailureClass() != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT || bc[0].GetFailed() != 1 {
		t.Errorf("by_class = %v, want [TIMEOUT 1]", bc)
	}
	if r.GetUnclassified() != 1 || r.GetTotal() != 2 {
		t.Errorf("unclassified/total = %d/%d, want 1/2", r.GetUnclassified(), r.GetTotal())
	}
}

func TestFailureStatsClassOrder(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	h := f.h
	at := mustTime(t, "2026-03-02T01:00:00Z")
	for i, c := range []ajsv1.FailureClass{
		ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR,
		ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION, ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION,
		ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT,
	} {
		h.seedFailureClass("team-a", h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "x", at.Add(time.Duration(i)*time.Minute)), c)
	}
	r := f.get(t, "", "UTC")
	want := []ajsv1.FailureClass{ajsv1.FailureClass_FAILURE_CLASS_CODE_EXCEPTION, ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT, ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR}
	if len(r.GetByClass()) != len(want) {
		t.Fatalf("by_class = %v, want %v", r.GetByClass(), want)
	}
	for i, c := range r.GetByClass() {
		if c.GetFailureClass() != want[i] {
			t.Errorf("by_class[%d] = %v, want %v (failed desc, then class)", i, c, want[i])
		}
	}
	if r.GetUnclassified() != 0 || r.GetTotal() != 4 {
		t.Errorf("unclassified/total = %d/%d, want 0/4", r.GetUnclassified(), r.GetTotal())
	}
}

func TestFailureStatsJobFilter(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	h := f.h
	a := h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "slow", mustTime(t, "2026-03-02T01:00:00Z"))
	h.seedFailureClass("team-a", a, ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT)
	b := h.seedFailedRun("team-a", f.jobB, f.verB, "failed", "tool", mustTime(t, "2026-03-03T05:00:00Z"))
	h.seedFailureClass("team-a", b, ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR)
	h.seedFailedRun("team-a", f.jobB, f.verB, "failed", "boom", mustTime(t, "2026-03-04T05:00:00Z"))

	r := f.get(t, "alpha", "UTC")
	if days := dayCells(t, r, "UTC"); len(days) != 1 || days[0] != (dayCell{"alpha", "2026-03-02", 1}) {
		t.Errorf("by_job_day = %v, want only alpha", days)
	}
	if hw := r.GetByHourOfWeek(); len(hw) != 1 || hw[0].GetHour() != 1 {
		t.Errorf("by_hour_of_week = %v, want only alpha's hour 1", hw)
	}
	if bc := r.GetByClass(); len(bc) != 1 || bc[0].GetFailureClass() != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT {
		t.Errorf("by_class = %v, want only alpha's TIMEOUT", bc)
	}
	if r.GetUnclassified() != 0 || r.GetTotal() != 1 {
		t.Errorf("unclassified/total = %d/%d, want 0/1", r.GetUnclassified(), r.GetTotal())
	}
}

func TestFailureStatsEmpty(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	f.h.seedFailedRun("team-a", f.jobA, f.verA, "succeeded", "", mustTime(t, "2026-03-02T01:00:00Z"))
	r := f.get(t, "", "UTC")
	if len(r.GetByJobDay()) != 0 || len(r.GetByHourOfWeek()) != 0 || len(r.GetByClass()) != 0 || r.GetUnclassified() != 0 || r.GetTotal() != 0 {
		t.Errorf("response = %v, want empty", r)
	}
}

func TestFailureStatsNamespaceScoped(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	h := f.h
	a := h.seedFailedRun("team-a", f.jobA, f.verA, "failed", "slow", mustTime(t, "2026-03-02T01:00:00Z"))
	h.seedFailureClass("team-a", a, ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT)
	// team-b has a same-named job with its own failure.
	jobB, verB := h.seedJobRow("team-b", "alpha")
	b := h.seedFailedRun("team-b", jobB, verB, "failed", "tool", mustTime(t, "2026-03-02T01:00:00Z"))
	h.seedFailureClass("team-b", b, ajsv1.FailureClass_FAILURE_CLASS_TOOL_ERROR)
	h.seedFailedRun("team-b", jobB, verB, "failed", "boom", mustTime(t, "2026-03-03T01:00:00Z"))

	for _, job := range []string{"", "alpha"} {
		r := f.get(t, job, "UTC")
		if r.GetTotal() != 1 || r.GetUnclassified() != 0 || len(r.GetByClass()) != 1 ||
			r.GetByClass()[0].GetFailureClass() != ajsv1.FailureClass_FAILURE_CLASS_TIMEOUT || len(r.GetByJobDay()) != 1 {
			t.Errorf("job %q: response = %v, want only team-a's one TIMEOUT", job, r)
		}
	}
}

func TestFailureStatsValidation(t *testing.T) {
	f := newFailureFixture(t, "2026-03-01T00:00:00Z", "2026-03-08T00:00:00Z")
	day := 24 * time.Hour
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(f.from.Add(d)) }
	tests := []struct {
		name string
		req  *ajsv1.GetFailureStatsRequest
		code connect.Code
	}{
		{"missing from", &ajsv1.GetFailureStatsRequest{To: at(day)}, connect.CodeInvalidArgument},
		{"missing to", &ajsv1.GetFailureStatsRequest{From: at(0)}, connect.CodeInvalidArgument},
		{"to equals from", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(0)}, connect.CodeInvalidArgument},
		{"to before from", &ajsv1.GetFailureStatsRequest{From: at(day), To: at(0)}, connect.CodeInvalidArgument},
		{"401 days", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(401 * day)}, connect.CodeInvalidArgument},
		{"400 days", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(400 * day)}, 0},
		{"bad zone", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(day), TimeZone: "Mars/Olympus"}, connect.CodeInvalidArgument},
		// Go loads "Local", Postgres rejects it.
		{"Local zone", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(day), TimeZone: "Local"}, connect.CodeInvalidArgument},
		{"empty zone is UTC", &ajsv1.GetFailureStatsRequest{From: at(0), To: at(day)}, 0},
		{"unknown job", &ajsv1.GetFailureStatsRequest{JobName: "nope", From: at(0), To: at(day)}, connect.CodeNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := failureStats(f.c, tc.req)
			if got := connect.CodeOf(err); err != nil && got != tc.code || err == nil && tc.code != 0 {
				t.Errorf("code = %v (%v), want %v", got, err, tc.code)
			}
		})
	}
}
