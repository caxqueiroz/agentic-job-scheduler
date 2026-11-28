package api_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
)

func newSchedHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, &memScheduler{schedules: map[string]schedules.Wanted{}})
}

func cronOnCalendar(t *testing.T, cal string) map[string]any {
	t.Helper()
	return map[string]any{"cron": "0 5 * * *", "timezone": "America/Sao_Paulo", "calendar": cal}
}

func businessDay(cal string, n int) map[string]any {
	return map[string]any{"timezone": "America/Sao_Paulo", "calendar": cal, "businessDay": map[string]any{"n": n, "at": "10:00"}}
}

// scheduleRow reads a job's schedule row: its generation and calendar name
// ("" when it names none).
func scheduleRow(t *testing.T, h *harness, ns, job string) (generation int64, calendar string) {
	t.Helper()
	err := h.pool.QueryRow(context.Background(), `
		SELECT s.generation, coalesce(c.name, '')
		FROM job_schedules s
		JOIN jobs j ON j.namespace_id = s.namespace_id AND j.id = s.job_id
		JOIN namespaces n ON n.id = s.namespace_id
		LEFT JOIN calendars c ON c.namespace_id = s.namespace_id AND c.id = s.calendar_id
		WHERE n.name = $1 AND j.name = $2`, ns, job).Scan(&generation, &calendar)
	if err != nil {
		t.Fatalf("read schedule row %s/%s: %v", ns, job, err)
	}
	return generation, calendar
}

func TestDeployScheduleCalendar(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	b := h.clients(h.token("team-b", auth.ScopeAdmin))

	_, err := deploySpec(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	wantCode(t, err, connect.CodeInvalidArgument)
	if want := `spec: schedule: calendar "br" does not exist in this namespace`; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}

	// A calendar of the same name in another namespace doesn't count.
	createCalendar(t, b, "br")
	_, err = deploySpec(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	wantCode(t, err, connect.CodeInvalidArgument)

	createCalendar(t, a, "br")
	mustDeploy(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 1)))
	if _, cal := scheduleRow(t, h, "team-a", "catalogue"); cal != "br" {
		t.Fatalf("catalogue calendar = %q, want br", cal)
	}
	if _, cal := scheduleRow(t, h, "team-a", "reports"); cal != "br" {
		t.Fatalf("reports calendar = %q, want br", cal)
	}
}

func TestDeployBusinessDayImpossible(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "mon-only",
		ajsv1.Weekday_WEEKDAY_TUESDAY, ajsv1.Weekday_WEEKDAY_WEDNESDAY, ajsv1.Weekday_WEEKDAY_THURSDAY,
		ajsv1.Weekday_WEEKDAY_FRIDAY, ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_SUNDAY)
	_, err := deploySpec(t, a, "reports", scheduledSpec(t, businessDay("mon-only", 6)))
	wantCode(t, err, connect.CodeInvalidArgument)
	if want := "can never have a 6th business day"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("mon-only", 5)))
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("mon-only", -5)))
}

func deleteCalendar(c clients, name string) error {
	_, err := c.calendars.DeleteCalendar(context.Background(), connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: name}))
	return err
}

func TestDeleteCalendarInUse(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))

	createCalendar(t, a, "br")
	mustDeploy(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	err := deleteCalendar(a, "br")
	wantCode(t, err, connect.CodeFailedPrecondition)
	if want := "calendar br is used by the schedules of jobs: catalogue"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}

	// Redeployed with a schedule without a calendar: no longer in use.
	mustDeploy(t, a, "catalogue", scheduledSpec(t, map[string]any{"cron": "0 5 * * *"}))
	if err := deleteCalendar(a, "br"); err != nil {
		t.Fatalf("delete after the job dropped the calendar: %v", err)
	}

	// Redeployed without a schedule (a tombstone): no longer in use.
	createCalendar(t, a, "br")
	mustDeploy(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	mustDeploy(t, a, "catalogue", scheduledSpec(t, nil))
	if err := deleteCalendar(a, "br"); err != nil {
		t.Fatalf("delete after the job dropped its schedule: %v", err)
	}

	// Many jobs: the first 10 by name, then a count.
	createCalendar(t, a, "br")
	for i := range 12 {
		mustDeploy(t, a, fmt.Sprintf("job-%02d", i), scheduledSpec(t, cronOnCalendar(t, "br")))
	}
	err = deleteCalendar(a, "br")
	wantCode(t, err, connect.CodeFailedPrecondition)
	if want := "job-00, job-01, job-02, job-03, job-04, job-05, job-06, job-07, job-08, job-09 and 2 more"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
}

func TestCalendarChangeBumpsSchedules(t *testing.T) {
	h := newSchedHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	b := h.clients(h.token("team-b", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	createCalendar(t, b, "br")
	mustDeploy(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 1)))
	mustDeploy(t, a, "plain", scheduledSpec(t, map[string]any{"cron": "0 5 * * *"}))
	mustDeploy(t, b, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))

	gens := func() [4]int64 {
		var g [4]int64
		g[0], _ = scheduleRow(t, h, "team-a", "catalogue")
		g[1], _ = scheduleRow(t, h, "team-a", "reports")
		g[2], _ = scheduleRow(t, h, "team-a", "plain")
		g[3], _ = scheduleRow(t, h, "team-b", "catalogue")
		return g
	}
	before := gens()
	if _, err := setHolidays(a, year2026()); err != nil {
		t.Fatal(err)
	}
	afterHolidays := gens()
	if want := [4]int64{before[0] + 1, before[1] + 1, before[2], before[3]}; afterHolidays != want {
		t.Fatalf("generations after SetHolidays = %v, want %v", afterHolidays, want)
	}
	if _, err := a.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: friSat})); err != nil {
		t.Fatal(err)
	}
	if got, want := gens(), [4]int64{afterHolidays[0] + 1, afterHolidays[1] + 1, afterHolidays[2], afterHolidays[3]}; got != want {
		t.Fatalf("generations after UpdateCalendar = %v, want %v", got, want)
	}
}

// Deploys naming a calendar and holiday updates of that calendar, at the
// same time, neither deadlock nor fail.
func TestDeployRacesSetHolidays(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	mustDeploy(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for range 20 {
		errs := make(chan error, 2)
		go func() {
			_, err := a.jobs.DeployJobVersion(ctx, connect.NewRequest(&ajsv1.DeployJobVersionRequest{
				JobName: "catalogue", Spec: scheduledSpec(t, cronOnCalendar(t, "br")), CodeRef: "registry.example/jobs:1",
			}))
			errs <- err
		}()
		go func() {
			_, err := a.calendars.SetHolidays(ctx, connect.NewRequest(year2026()))
			errs <- err
		}()
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent deploy and SetHolidays: %v", err)
			}
		}
	}
}

func sevenTimes() []time.Time {
	base := time.Date(2026, time.December, 1, 13, 0, 0, 0, time.UTC)
	out := make([]time.Time, 7)
	for i := range out {
		out[i] = base.AddDate(0, i, 0)
	}
	return out
}

func getSchedule(t *testing.T, c clients, job string) *ajsv1.JobSchedule {
	t.Helper()
	resp, err := c.schedules.GetSchedule(context.Background(), connect.NewRequest(&ajsv1.GetScheduleRequest{JobName: job}))
	if err != nil {
		t.Fatalf("get schedule %s: %v", job, err)
	}
	return resp.Msg.GetSchedule()
}

func TestGetScheduleBusinessDay(t *testing.T) {
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}, next: sevenTimes()}
	h := newHarnessWith(t, mem)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	soon := time.Now().In(loc).AddDate(0, 0, 30).Format("2006-01-02")
	if _, err := setHolidays(a, &ajsv1.SetHolidaysRequest{Name: "br", From: soon, To: soon, HolidaysThrough: soon}); err != nil {
		t.Fatal(err)
	}
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 1)))

	s := getSchedule(t, a, "reports")
	if s.GetCalendar() != "br" || s.GetBusinessDay().GetN() != 1 || s.GetBusinessDay().GetAt() != "10:00" || s.GetCron() != "" {
		t.Fatalf("schedule = %v", s)
	}
	if want := "1st business day of the month at 10:00, America/Sao_Paulo, calendar br"; s.GetDescription() != want {
		t.Fatalf("description = %q, want %q", s.GetDescription(), want)
	}
	if got := s.GetNextRunTimes(); len(got) != 5 || !got[0].AsTime().Equal(sevenTimes()[0]) || !got[4].AsTime().Equal(sevenTimes()[4]) {
		t.Fatalf("next run times = %v, want the first 5", got)
	}
	if s.GetNextRunTimesUnavailable() {
		t.Fatal("next run times flagged unavailable")
	}
	if want := "calendar br has holidays only through " + soon + "; runs after that ignore holidays"; s.GetCoverageWarning() != want {
		t.Fatalf("coverage warning = %q, want %q", s.GetCoverageWarning(), want)
	}

	later := time.Now().In(loc).AddDate(1, 2, 0).Format("2006-01-02")
	if _, err := setHolidays(a, &ajsv1.SetHolidaysRequest{Name: "br", From: soon, To: soon, HolidaysThrough: later}); err != nil {
		t.Fatal(err)
	}
	if w := getSchedule(t, a, "reports").GetCoverageWarning(); w != "" {
		t.Fatalf("coverage warning after the list was extended = %q", w)
	}
}

func TestGetScheduleNextTimesUnavailable(t *testing.T) {
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}, nextErr: errors.New("temporal unavailable")}
	h := newHarnessWith(t, mem)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	mustDeploy(t, a, "nightly", scheduledSpec(t, map[string]any{"cron": "0 5 * * *"}))
	s := getSchedule(t, a, "nightly")
	if len(s.GetNextRunTimes()) != 0 || !s.GetNextRunTimesUnavailable() {
		t.Fatalf("schedule = %v, want no next run times, flagged unavailable", s)
	}
}

func TestDeployResponseHasNextRuns(t *testing.T) {
	mem := &memScheduler{schedules: map[string]schedules.Wanted{}, next: sevenTimes()}
	h := newHarnessWith(t, mem)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	s := mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 1))).GetSchedule()
	if s.GetDescription() == "" || len(s.GetNextRunTimes()) != 5 {
		t.Fatalf("deploy response schedule = %v", s)
	}
	if want := "calendar br has no holidays entered; runs ignore holidays"; s.GetCoverageWarning() != want {
		t.Fatalf("coverage warning = %q, want %q", s.GetCoverageWarning(), want)
	}
}

func TestGetScheduleWithoutCalendar(t *testing.T) {
	h := newSchedHarness(t)
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	mustDeploy(t, a, "nightly", scheduledSpec(t, map[string]any{"cron": "0 5 * * *"}))
	s := getSchedule(t, a, "nightly")
	if s.GetDescription() != "0 5 * * *, UTC" || s.GetCoverageWarning() != "" || s.GetCalendar() != "" {
		t.Fatalf("schedule = %v", s)
	}
}

// A job's first deploy onto a calendar waits for a calendar change in
// progress, so its first sync reads the new holidays: the change's bump
// can't see the deploy's row yet.
func TestFirstDeployWaitsForCalendarChange(t *testing.T) {
	h := newSchedHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")

	tx, err := h.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// What SetHolidays and UpdateCalendar hold until they commit.
	if _, err := tx.Exec(ctx, `SELECT id FROM calendars WHERE name = 'br' FOR NO KEY UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := deploySpec(t, a, "catalogue", scheduledSpec(t, cronOnCalendar(t, "br")))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the deploy did not wait for the calendar change in progress (err %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("deploy after the change committed: %v", err)
	}
}

// A weekend change that would leave a business-day schedule on the
// calendar without its Nth business day is refused.
func TestUpdateCalendarKeepsBusinessDaysReachable(t *testing.T) {
	h := newSchedHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, a, "br")
	mustDeploy(t, a, "reports", scheduledSpec(t, businessDay("br", 20)))
	monOnly := []ajsv1.Weekday{
		ajsv1.Weekday_WEEKDAY_TUESDAY, ajsv1.Weekday_WEEKDAY_WEDNESDAY, ajsv1.Weekday_WEEKDAY_THURSDAY,
		ajsv1.Weekday_WEEKDAY_FRIDAY, ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_SUNDAY,
	}
	_, err := a.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: monOnly}))
	wantCode(t, err, connect.CodeFailedPrecondition)
	if want := "job reports runs on the 20th business day"; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	if cal, err := getCalendar(a, "br", 0); err != nil || len(cal.GetWeekendDays()) != 2 {
		t.Fatalf("weekend changed anyway: %v, %v", cal, err)
	}
	// A change that keeps the 20th business day reachable is fine.
	if _, err := a.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: friSat})); err != nil {
		t.Fatal(err)
	}
}

func TestDeployRefusesBadEventTask(t *testing.T) {
	h := newSchedHarness(t)
	c := h.clients(h.token("team-a", auth.ScopeAdmin))
	spec := func(acceptSince string) *structpb.Struct {
		return mustStruct(t, map[string]any{
			"tasks": []any{map[string]any{
				"id": "close", "kind": "TASK_KIND_EVENT",
				"config":   map[string]any{"name": "month_end_close", "accept_since": acceptSince},
				"timeouts": map[string]any{"eventWait": "36000s"},
			}},
		})
	}
	_, err := deploySpec(t, c, "closing", spec("1814400s")) // 21 days
	wantCode(t, err, connect.CodeInvalidArgument)
	if want := `spec: task "close": accept_since must be at most 20 days`; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to contain %q", err, want)
	}
	mustDeploy(t, c, "closing", spec("432000s"))
}
