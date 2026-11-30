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

func listSchedules(c clients, from, to time.Time) (*ajsv1.ListSchedulesResponse, error) {
	req := &ajsv1.ListSchedulesRequest{}
	if !from.IsZero() {
		req.From = timestamppb.New(from)
	}
	if !to.IsZero() {
		req.To = timestamppb.New(to)
	}
	resp, err := c.insights.ListSchedules(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func scheduledByJob(t *testing.T, r *ajsv1.ListSchedulesResponse, job string) *ajsv1.ScheduledJob {
	t.Helper()
	for _, s := range r.GetSchedules() {
		if s.GetSchedule().GetJobName() == job {
			return s
		}
	}
	t.Fatalf("schedule of %q missing from response", job)
	return nil
}

func TestListSchedulesWindow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now().UTC()

	daily, dv := h.seedJobRow("team-a", "daily")
	h.seedSchedule("team-a", daily, dv, "0 9 * * *")
	paused, pv := h.seedJobRow("team-a", "paused")
	h.seedSchedule("team-a", paused, pv, "0 9 * * *")
	gone, gv := h.seedJobRow("team-a", "gone")
	h.seedSchedule("team-a", gone, gv, "0 9 * * *")
	other, ov := h.seedJobRow("team-b", "other")
	h.seedSchedule("team-b", other, ov, "0 9 * * *")
	if _, err := h.pool.Exec(ctx, "UPDATE job_schedules SET paused = true WHERE job_id = $1", paused); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, "UPDATE job_schedules SET deleted = true WHERE job_id = $1", gone); err != nil {
		t.Fatal(err)
	}

	c := h.clients(h.token("team-a", auth.ScopeRead))
	resp, err := listSchedules(c, now, now.Add(7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(resp.GetSchedules()); n != 2 {
		t.Fatalf("got %d schedules, want daily and paused", n)
	}
	if resp.GetSchedules()[0].GetSchedule().GetJobName() != "daily" {
		t.Errorf("not ordered by job name: %v", resp.GetSchedules())
	}

	d := scheduledByJob(t, resp, "daily")
	if len(d.GetRunTimes()) != 7 || len(d.GetRunDates()) != 7 || d.GetTruncated() {
		t.Errorf("daily: %d times, %d dates, truncated %v; want 7, 7, false", len(d.GetRunTimes()), len(d.GetRunDates()), d.GetTruncated())
	}
	if len(d.GetSchedule().GetNextRunTimes()) != 1 || d.GetSchedule().GetNextRunTimes()[0].AsTime() != d.GetRunTimes()[0].AsTime() {
		t.Errorf("next_run_times = %v, want the first run time %v", d.GetSchedule().GetNextRunTimes(), d.GetRunTimes()[0].AsTime())
	}
	if d.GetSchedule().GetJobVersion() != 1 || d.GetSchedule().GetCron() != "0 9 * * *" {
		t.Errorf("schedule view not filled: %v", d.GetSchedule())
	}
	p := scheduledByJob(t, resp, "paused")
	if !p.GetSchedule().GetPaused() || len(p.GetRunTimes()) != 0 || len(p.GetRunDates()) != 0 || len(p.GetSchedule().GetNextRunTimes()) != 0 {
		t.Errorf("paused: %v", p)
	}
}

func TestListSchedulesDense(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UTC()
	job, v := h.seedJobRow("team-a", "dense")
	h.seedSchedule("team-a", job, v, "* * * * *")

	c := h.clients(h.token("team-a", auth.ScopeRead))
	resp, err := listSchedules(c, now, now.Add(3*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s := scheduledByJob(t, resp, "dense")
	if len(s.GetRunTimes()) != 200 || !s.GetTruncated() {
		t.Errorf("%d times, truncated %v; want 200, true", len(s.GetRunTimes()), s.GetTruncated())
	}
	if n := len(s.GetRunDates()); n < 3 || n > 4 {
		t.Errorf("run_dates = %v, want 3 or 4", s.GetRunDates())
	}
}

func TestListSchedulesHolidays(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now().UTC()
	nsID := h.namespaceUUID("team-a")

	calID := uuid.New()
	if _, err := h.pool.Exec(ctx, "INSERT INTO calendars (id, namespace_id, name, weekend_days) VALUES ($1, $2, 'br', '{}')", calID, nsID); err != nil {
		t.Fatal(err)
	}
	near := now.AddDate(0, 0, 2)
	far := now.AddDate(0, 0, 40)
	for _, hd := range []struct {
		d    time.Time
		name string
	}{{near, "Synthetic Near Day"}, {far, "Synthetic Far Day"}} {
		if _, err := h.pool.Exec(ctx, "INSERT INTO calendar_holidays (namespace_id, calendar_id, date, name) VALUES ($1, $2, $3, $4)",
			nsID, calID, hd.d.Format("2006-01-02"), hd.name); err != nil {
			t.Fatal(err)
		}
	}
	job, v := h.seedJobRow("team-a", "cal-job")
	h.seedSchedule("team-a", job, v, "0 9 * * *")
	if _, err := h.pool.Exec(ctx, "UPDATE job_schedules SET calendar_id = $1 WHERE job_id = $2", calID, job); err != nil {
		t.Fatal(err)
	}

	c := h.clients(h.token("team-a", auth.ScopeRead))
	resp, err := listSchedules(c, now, now.Add(7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s := scheduledByJob(t, resp, "cal-job")
	if len(s.GetHolidays()) != 1 || s.GetHolidays()[0].GetName() != "Synthetic Near Day" ||
		s.GetHolidays()[0].GetDate() != near.Format("2006-01-02") {
		t.Fatalf("holidays = %v, want only the near one", s.GetHolidays())
	}
	if s.GetSchedule().GetCalendar() != "br" {
		t.Errorf("calendar = %q", s.GetSchedule().GetCalendar())
	}
	for _, rt := range s.GetRunTimes() {
		if rt.AsTime().Format("2006-01-02") == near.Format("2006-01-02") {
			t.Errorf("run on holiday: %v", rt.AsTime())
		}
	}
	if len(s.GetRunTimes()) < 6 || len(s.GetRunTimes()) > 7 {
		t.Errorf("%d run times, want 6 or 7 with one holiday skipped", len(s.GetRunTimes()))
	}
}

func TestListSchedulesValidation(t *testing.T) {
	h := newHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeRead))
	from := time.Now().UTC().Truncate(time.Minute)
	tests := []struct {
		name    string
		from    time.Time
		to      time.Time
		wantErr bool
	}{
		{name: "to missing", from: from, wantErr: true},
		{name: "to equals from", from: from, to: from, wantErr: true},
		{name: "to before from", from: from, to: from.Add(-time.Hour), wantErr: true},
		{name: "769h", from: from, to: from.Add(769 * time.Hour), wantErr: true},
		{name: "768h", from: from, to: from.Add(768 * time.Hour)},
		{name: "745h", from: from, to: from.Add(745 * time.Hour)},
		{name: "from defaults to now", to: time.Now().Add(time.Hour)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := listSchedules(c, tt.from, tt.to)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			wantCode(t, err, connect.CodeInvalidArgument)
		})
	}
}

func TestListSchedulesPastFromClamped(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UTC()
	job, v := h.seedJobRow("team-a", "daily")
	h.seedSchedule("team-a", job, v, "0 * * * *")

	c := h.clients(h.token("team-a", auth.ScopeRead))
	resp, err := listSchedules(c, now.Add(-10*24*time.Hour), now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	s := scheduledByJob(t, resp, "daily")
	if len(s.GetRunTimes()) == 0 {
		t.Fatal("no run times")
	}
	for _, rt := range s.GetRunTimes() {
		if rt.AsTime().Before(now.Add(-time.Second)) {
			t.Errorf("run time %v is in the past", rt.AsTime())
		}
	}
}

// next_run_times is the next run from now, whatever window is viewed.
func TestListSchedulesNextRunOutsideWindow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now().UTC()
	job, v := h.seedJobRow("team-a", "daily")
	h.seedSchedule("team-a", job, v, "0 9 * * *")
	paused, pv := h.seedJobRow("team-a", "paused")
	h.seedSchedule("team-a", paused, pv, "0 9 * * *")
	if _, err := h.pool.Exec(ctx, "UPDATE job_schedules SET paused = true WHERE job_id = $1", paused); err != nil {
		t.Fatal(err)
	}

	next := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.UTC)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	c := h.clients(h.token("team-a", auth.ScopeRead))
	for name, win := range map[string][2]time.Time{
		"next month": {now.AddDate(0, 0, 40), now.AddDate(0, 0, 70)},
		"past month": {now.AddDate(0, 0, -40), now.AddDate(0, 0, -10)},
	} {
		resp, err := listSchedules(c, win[0], win[1])
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		d := scheduledByJob(t, resp, "daily")
		got := d.GetSchedule().GetNextRunTimes()
		if len(got) != 1 || !got[0].AsTime().Equal(next) {
			t.Errorf("%s: next_run_times = %v, want [%v]", name, got, next)
		}
		if p := scheduledByJob(t, resp, "paused"); len(p.GetSchedule().GetNextRunTimes()) != 0 {
			t.Errorf("%s: paused next_run_times = %v, want empty", name, p.GetSchedule().GetNextRunTimes())
		}
	}
}
