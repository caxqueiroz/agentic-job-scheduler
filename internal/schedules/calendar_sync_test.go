package schedules

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"go.temporal.io/sdk/client"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
)

var allDay = struct{ h, m, s []client.ScheduleRange }{
	h: []client.ScheduleRange{{Start: 0, End: 23}},
	m: []client.ScheduleRange{{Start: 0, End: 59}},
	s: []client.ScheduleRange{{Start: 0, End: 59}},
}

// Skip entries must cover the whole day: Temporal's calendar spec takes an
// unset hour, minute or second as 0, which would skip only midnight.
func TestSpecEncoding(t *testing.T) {
	plain := spec(Wanted{Cron: "0 5 * * *", Timezone: "UTC"})
	if len(plain.Skip) != 0 || len(plain.Calendars) != 0 || !slices.Equal(plain.CronExpressions, []string{"0 5 * * *"}) {
		t.Fatalf("plain cron spec = %+v", plain)
	}

	cron := spec(Wanted{
		Cron: "0 5 * * *", Timezone: "America/Sao_Paulo",
		Weekend:   []time.Weekday{time.Saturday, time.Sunday},
		SkipDates: []calendar.Date{{Year: 2026, Month: time.December, Day: 25}},
	})
	if !slices.Equal(cron.CronExpressions, []string{"0 5 * * *"}) || cron.TimeZoneName != "America/Sao_Paulo" || len(cron.Skip) != 2 {
		t.Fatalf("cron + calendar spec = %+v", cron)
	}
	for _, s := range cron.Skip {
		if !slices.Equal(s.Hour, allDay.h) || !slices.Equal(s.Minute, allDay.m) || !slices.Equal(s.Second, allDay.s) {
			t.Fatalf("skip entry does not cover the whole day: %+v", s)
		}
	}
	if w := cron.Skip[0].DayOfWeek; !slices.Equal(w, []client.ScheduleRange{{Start: 6, End: 6}, {Start: 0, End: 0}}) {
		t.Errorf("weekend skip = %+v", w)
	}
	h := cron.Skip[1]
	if !slices.Equal(h.Year, []client.ScheduleRange{{Start: 2026, End: 2026}}) || !slices.Equal(h.Month, []client.ScheduleRange{{Start: 12, End: 12}}) ||
		!slices.Equal(h.DayOfMonth, []client.ScheduleRange{{Start: 25, End: 25}}) {
		t.Errorf("holiday skip = %+v", h)
	}

	bd := spec(Wanted{Timezone: "UTC", RunAt: []LocalTime{{Date: calendar.Date{Year: 2027, Month: time.January, Day: 4}, Hour: 10, Minute: 30}}})
	if len(bd.CronExpressions) != 0 || len(bd.Skip) != 0 || len(bd.Calendars) != 1 {
		t.Fatalf("business day spec = %+v", bd)
	}
	c := bd.Calendars[0]
	exact := func(v int) []client.ScheduleRange { return []client.ScheduleRange{{Start: v, End: v}} }
	if !slices.Equal(c.Year, exact(2027)) || !slices.Equal(c.Month, exact(1)) || !slices.Equal(c.DayOfMonth, exact(4)) ||
		!slices.Equal(c.Hour, exact(10)) || !slices.Equal(c.Minute, exact(30)) || !slices.Equal(c.Second, exact(0)) {
		t.Errorf("business day entry = %+v", c)
	}
}

func applyAndNext(t *testing.T, w Wanted) []time.Time {
	t.Helper()
	c := testtemporal.Client(t)
	s := NewTemporalScheduler(c, "orch-test")
	w.ScheduleID, w.NamespaceID, w.JobVersionID, w.Overlap = "ajs-test-"+uuid.NewString(), uuid.New(), uuid.New(), OverlapSkip
	t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })
	if err := s.Apply(context.Background(), w); err != nil {
		t.Fatalf("apply: %v", err)
	}
	return describe(t, c, w.ScheduleID).Info.NextActionTimes
}

func localDate(tm time.Time, loc *time.Location) calendar.Date {
	y, m, d := tm.In(loc).Date()
	return calendar.Date{Year: y, Month: m, Day: d}
}

func dateOfTime(tm time.Time) calendar.Date {
	y, m, d := tm.Date()
	return calendar.Date{Year: y, Month: m, Day: d}
}

func TestApplySkipsHolidaysAtCronTime(t *testing.T) {
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	holiday := holidayAfterARun(dateOfTime(time.Now().In(loc)))
	next := applyAndNext(t, Wanted{
		Cron: "0 5 * * *", Timezone: "America/Sao_Paulo",
		Weekend: []time.Weekday{time.Saturday, time.Sunday}, SkipDates: []calendar.Date{holiday},
	})
	if len(next) < 5 {
		t.Fatalf("next action times = %v", next)
	}
	var before, after bool
	for _, tm := range next {
		d := localDate(tm, loc)
		if d == holiday || d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			t.Errorf("runs at %s, on %s (%s)", tm, d, d.Weekday())
		}
		if h, m, _ := tm.In(loc).Clock(); h != 5 || m != 0 {
			t.Errorf("runs at %s, want 05:00 local", tm)
		}
		before = before || d.Before(holiday)
		after = after || holiday.Before(d)
	}
	if !before || !after {
		t.Fatalf("want runs on both sides of the holiday %s: %v", holiday, next)
	}
}

// holidayAfterARun picks a weekday holiday with a weekday run before it:
// the second weekday from the day after tomorrow on. Today's 05:00 run
// may already have passed, so tomorrow is never counted.
func holidayAfterARun(today calendar.Date) calendar.Date {
	d, weekdays := today.AddDays(1), 0
	for weekdays < 2 {
		d = d.AddDays(1)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			weekdays++
		}
	}
	return d
}

// Whatever weekday the test runs on, a 05:00 run on a weekday falls
// strictly between tomorrow and the holiday.
func TestHolidayAfterARun(t *testing.T) {
	start := calendar.Date{Year: 2026, Month: time.November, Day: 23} // a Monday
	for i := range 7 {
		today := start.AddDays(i)
		h := holidayAfterARun(today)
		if h.Weekday() == time.Saturday || h.Weekday() == time.Sunday {
			t.Errorf("today %s: holiday %s is on a weekend", today, h)
		}
		var runBefore bool
		for d := today.AddDays(2); d.Before(h); d = d.AddDays(1) {
			runBefore = runBefore || (d.Weekday() != time.Saturday && d.Weekday() != time.Sunday)
		}
		if !runBefore {
			t.Errorf("today %s (%s): no weekday run before holiday %s", today, today.Weekday(), h)
		}
	}
}

// A cron at 23:30 in São Paulo fires at 02:30 UTC the next day; the local
// date decides whether it is a holiday.
func TestApplySkipsByLocalDate(t *testing.T) {
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	holiday := dateOfTime(time.Now().In(loc)).AddDays(3)
	next := applyAndNext(t, Wanted{Cron: "30 23 * * *", Timezone: "America/Sao_Paulo", SkipDates: []calendar.Date{holiday}})
	var dayBefore bool
	for _, tm := range next {
		switch localDate(tm, loc) {
		case holiday:
			t.Errorf("runs at %s, on the local holiday %s", tm, holiday)
		case holiday.AddDays(-1):
			dayBefore = true // 02:30 UTC on the holiday's UTC date
		}
	}
	if !dayBefore {
		t.Fatalf("the run of the day before the holiday is missing: %v", next)
	}
}

func TestApplyBusinessDayEntries(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Lisbon")
	now := time.Now().In(loc)
	// The next last Sunday of March, when Lisbon moves to summer time.
	dst := func(y int) calendar.Date {
		d := calendar.Date{Year: y, Month: time.March, Day: 31}
		for d.Weekday() != time.Sunday {
			d = d.AddDays(-1)
		}
		return d
	}
	change := dst(now.Year())
	if !dateOfTime(now).AddDays(1).Before(change) {
		change = dst(now.Year() + 1)
	}
	today := dateOfTime(now)
	at := []LocalTime{{Date: today.AddDays(2), Hour: 10}, {Date: today.AddDays(9), Hour: 10, Minute: 15}, {Date: change, Hour: 10}}
	slices.SortFunc(at, func(a, b LocalTime) int {
		if a.Date.Before(b.Date) {
			return -1
		}
		return 1
	})
	next := applyAndNext(t, Wanted{Timezone: "Europe/Lisbon", RunAt: at})
	var want []time.Time
	for _, a := range at {
		want = append(want, time.Date(a.Date.Year, a.Date.Month, a.Date.Day, a.Hour, a.Minute, 0, 0, loc))
	}
	if len(next) != len(want) {
		t.Fatalf("next = %v, want %v", next, want)
	}
	for i := range want {
		if !next[i].Equal(want[i]) {
			t.Fatalf("next = %v, want %v", next, want)
		}
	}
}

func TestApplyLargeSkipList(t *testing.T) {
	today := dateOfTime(time.Now())
	var dates []calendar.Date
	for i := range 400 {
		dates = append(dates, today.AddDays(i+1))
	}
	if next := applyAndNext(t, Wanted{Cron: "0 5 * * *", Timezone: "UTC", SkipDates: dates}); len(next) == 0 {
		t.Fatal("no next action times after the skipped days")
	}
}

func TestApplyWithoutCalendarUnchanged(t *testing.T) {
	c := testtemporal.Client(t)
	s := NewTemporalScheduler(c, "orch-test")
	w := Wanted{ScheduleID: "ajs-test-" + uuid.NewString(), NamespaceID: uuid.New(), JobVersionID: uuid.New(), Cron: "0 5 * * *", Timezone: "UTC", Overlap: OverlapSkip}
	t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })
	if err := s.Apply(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if d := describe(t, c, w.ScheduleID); len(d.Schedule.Spec.Skip) != 0 {
		t.Fatalf("skip = %+v", d.Schedule.Spec.Skip)
	}
}

// --- Syncer: computing the wanted state from the calendar ---

func (e *env) calendar(t *testing.T, name string, holidays ...string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	c, err := e.q.InsertCalendar(ctx, db.InsertCalendarParams{NamespaceID: e.ns, Name: name, WeekendDays: []int16{6, 7}})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range holidays {
		e.holiday(t, c.ID, h)
	}
	return c.ID
}

func (e *env) holiday(t *testing.T, calID uuid.UUID, date string) {
	t.Helper()
	d, err := calendar.ParseDate(date)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.InsertCalendarHoliday(context.Background(), db.InsertCalendarHolidayParams{
		NamespaceID: e.ns, CalendarID: calID, Date: pgtype.Date{Time: time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC), Valid: true}, Name: "Synthetic Day",
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) putCalendar(t *testing.T, calID uuid.UUID, cron string, n int) {
	t.Helper()
	p := db.PutScheduleWantedParams{
		NamespaceID: e.ns, JobID: e.job, JobVersionID: e.versions[0], TemporalScheduleID: e.id,
		Cron: cron, Timezone: "America/Sao_Paulo", Overlap: OverlapSkip, CalendarID: &calID,
	}
	if n != 0 {
		p.BusinessDayN = pgtype.Int2{Int16: int16(n), Valid: true}
		p.BusinessDayAt = pgtype.Text{String: "10:00", Valid: true}
	}
	if _, err := e.q.PutScheduleWanted(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func fixedNow() time.Time { return time.Date(2026, time.November, 25, 12, 0, 0, 0, time.UTC) }

func newCalendarSyncer(e *env, f Scheduler) *Syncer {
	return NewSyncer(e.pool, f, slog.New(slog.DiscardHandler), Config{Timeout: 10 * time.Second, Now: fixedNow})
}

func TestSyncerComputesBusinessDays(t *testing.T) {
	e := newEnv(t)
	f := newFakeScheduler()
	cal := e.calendar(t, "br", "2027-01-01", "2027-02-01")
	e.putCalendar(t, cal, "", 1)
	if err := newCalendarSyncer(e, f).Sync(context.Background(), e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	w, _ := f.get(e.id)
	if w.Cron != "" || len(w.RunAt) != 13 {
		t.Fatalf("wanted = %+v", w)
	}
	for i, want := range []string{"2026-12-01", "2027-01-04", "2027-02-02"} {
		if got := w.RunAt[i]; got.Date.String() != want || got.Hour != 10 || got.Minute != 0 {
			t.Errorf("run %d = %+v, want %s 10:00", i, got, want)
		}
	}
	loc, _ := time.LoadLocation("America/Sao_Paulo")
	if got, want := e.row(t).HorizonUntil.Time, time.Date(2027, time.December, 26, 0, 0, 0, 0, loc); !got.Equal(want) {
		t.Fatalf("horizon_until = %s, want %s", got, want)
	}
}

func TestSyncerCronCalendarSkips(t *testing.T) {
	e := newEnv(t)
	f := newFakeScheduler()
	cal := e.calendar(t, "br", "2026-11-20", "2026-12-25", "2027-12-24", "2028-01-01")
	e.putCalendar(t, cal, "0 5 * * *", 0)
	if err := newCalendarSyncer(e, f).Sync(context.Background(), e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	w, _ := f.get(e.id)
	if w.Cron != "0 5 * * *" || !slices.Equal(w.Weekend, []time.Weekday{time.Saturday, time.Sunday}) {
		t.Fatalf("wanted = %+v", w)
	}
	var got []string
	for _, d := range w.SkipDates {
		got = append(got, d.String())
	}
	// Past holidays and holidays after the horizon (2027-12-25) are left out.
	if want := []string{"2026-12-25", "2027-12-24"}; !slices.Equal(got, want) {
		t.Fatalf("skip dates = %v, want %v", got, want)
	}
}

func TestReconcilerRollsHorizon(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := newCalendarSyncer(e, f)
	cal := e.calendar(t, "br")
	e.putCalendar(t, cal, "", 1)
	if err := s.Sync(ctx, e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	setHorizon := func(d time.Duration) {
		if _, err := e.pool.Exec(ctx, "UPDATE job_schedules SET horizon_until = $1 WHERE job_id = $2", fixedNow().Add(d), e.job); err != nil {
			t.Fatal(err)
		}
	}
	setHorizon(31 * 24 * time.Hour)
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 0 {
		t.Fatalf("31 days left: reconciled %d, %v; want 0", n, err)
	}
	setHorizon(29 * 24 * time.Hour)
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 1 {
		t.Fatalf("29 days left: reconciled %d, %v; want 1", n, err)
	}
	if got := e.row(t).HorizonUntil.Time; !got.After(fixedNow().Add(300 * 24 * time.Hour)) {
		t.Fatalf("horizon not renewed: %s", got)
	}

	// A schedule without a calendar is never re-applied for its horizon.
	e.put(t, "0 5 * * *", 1)
	if err := s.Sync(ctx, e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	setHorizon(time.Hour)
	if n, err := s.ReconcileOnce(ctx); err != nil || n != 0 {
		t.Fatalf("no calendar: reconciled %d, %v; want 0", n, err)
	}
}

func TestSyncerCalendarChangeResyncs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	s := newCalendarSyncer(e, f)
	cal := e.calendar(t, "br")
	e.putCalendar(t, cal, "0 5 * * *", 0)
	if err := s.Sync(ctx, e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	e.holiday(t, cal, "2027-03-01")
	if _, err := e.q.BumpCalendarSchedules(ctx, db.BumpCalendarSchedulesParams{NamespaceID: e.ns, CalendarID: &cal}); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(ctx, e.ns, e.job); err != nil {
		t.Fatal(err)
	}
	w, _ := f.get(e.id)
	if !slices.Contains(w.SkipDates, calendar.Date{Year: 2027, Month: time.March, Day: 1}) {
		t.Fatalf("skip dates = %v, want 2027-03-01 among them", w.SkipDates)
	}
}

// A failure computing the wanted state is recorded in the row, like a
// Temporal failure, so the schedule shows why it is pending.
func TestSyncerRecordsWantedErrors(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	f := newFakeScheduler()
	cal := e.calendar(t, "br")
	e.putCalendar(t, cal, "0 5 * * *", 0)
	if _, err := e.pool.Exec(ctx, "UPDATE job_schedules SET timezone = 'Mars/Olympus' WHERE job_id = $1", e.job); err != nil {
		t.Fatal(err)
	}
	if err := newCalendarSyncer(e, f).Sync(ctx, e.ns, e.job); err == nil {
		t.Fatal("sync succeeded with an unknown time zone")
	}
	if r := e.row(t); !r.SyncError.Valid || !strings.Contains(r.SyncError.String, "Mars/Olympus") || r.SyncedGeneration == r.Generation {
		t.Fatalf("row after a failed sync: sync_error %v, generation %d synced %d", r.SyncError, r.Generation, r.SyncedGeneration)
	}
}

// A business-day schedule with no run in the horizon still applies: Temporal
// keeps a schedule that never fires, on create and on update.
func TestApplyBusinessDayWithoutRuns(t *testing.T) {
	c := testtemporal.Client(t)
	s := NewTemporalScheduler(c, "orch-test")
	w := Wanted{ScheduleID: "ajs-test-" + uuid.NewString(), NamespaceID: uuid.New(), JobVersionID: uuid.New(), Timezone: "UTC", Overlap: OverlapSkip}
	t.Cleanup(func() { _ = s.Delete(context.Background(), w.ScheduleID) })
	if err := s.Apply(context.Background(), w); err != nil {
		t.Fatalf("create with no runs: %v", err)
	}
	if next := describe(t, c, w.ScheduleID).Info.NextActionTimes; len(next) != 0 {
		t.Fatalf("next = %v, want none", next)
	}
	w.RunAt = []LocalTime{{Date: dateOfTime(time.Now()).AddDays(5), Hour: 10}}
	if err := s.Apply(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	w.RunAt = nil
	if err := s.Apply(context.Background(), w); err != nil {
		t.Fatalf("update to no runs: %v", err)
	}
	if next := describe(t, c, w.ScheduleID).Info.NextActionTimes; len(next) != 0 {
		t.Fatalf("next after update = %v, want none", next)
	}
}
