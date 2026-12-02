package schedules

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

// MaxRunTimes is the most run times one schedule yields for a window.
const MaxRunTimes = 200

// cronSets is a parsed cron expression: one bit set per field.
type cronSets struct {
	minute, hour, dom, month, dow uint64
}

// parseCron parses an expression ValidateCron accepts. Day of week 7 is
// Sunday. Like Temporal, every field must match, including day of month
// together with day of week.
func parseCron(expr string) (cronSets, error) {
	if _, err := ValidateCron(expr); err != nil {
		return cronSets{}, err
	}
	var sets [5]uint64
	for i, text := range strings.Fields(expr) {
		for item := range strings.SplitSeq(text, ",") {
			bits, err := cronFields[i].itemSet(item)
			if err != nil {
				return cronSets{}, err
			}
			sets[i] |= bits
		}
	}
	if sets[4]&(1<<7) != 0 {
		sets[4] = sets[4]&^(1<<7) | 1
	}
	return cronSets{minute: sets[0], hour: sets[1], dom: sets[2], month: sets[3], dow: sets[4]}, nil
}

// itemSet is the set of values one comma-separated item of f selects:
// "*", a value, a range, each with an optional step. A value with a step
// runs to the top of the field.
func (f cronField) itemSet(item string) (uint64, error) {
	base, step, hasStep := strings.Cut(item, "/")
	n := 1
	if hasStep {
		n, _ = digits(step)
	}
	start, end := f.low, f.high
	if base != "*" {
		startText, endText, isRange := strings.Cut(base, "-")
		var err error
		if start, err = f.value(startText); err != nil {
			return 0, err
		}
		switch {
		case isRange:
			if end, err = f.value(endText); err != nil {
				return 0, err
			}
		case !hasStep:
			end = start
		}
	}
	var bits uint64
	for v := start; v <= end; v += n {
		bits |= 1 << v
	}
	return bits, nil
}

func (s cronSets) matchesDate(d calendar.Date) bool {
	return s.month&(1<<d.Month) != 0 && s.dom&(1<<d.Day) != 0 && s.dow&(1<<d.Weekday()) != 0
}

// wallTimes returns the instants at which hour:minute happens on the local
// date d in loc, in ascending order. A wall time in a spring-forward gap
// does not exist and yields none; one in a fall-back hour happens twice and
// yields both.
func wallTimes(loc *time.Location, d calendar.Date, hour, minute int) []time.Time {
	t := time.Date(d.Year, d.Month, d.Day, hour, minute, 0, 0, loc)
	if t.Hour() != hour || t.Minute() != minute {
		return nil
	}
	out := []time.Time{t}
	for _, o := range []time.Time{t.Add(-time.Hour), t.Add(time.Hour)} {
		if o.In(loc).Day() == d.Day && o.Hour() == hour && o.Minute() == minute {
			out = append(out, o)
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return out
}

// dayTimes is the run times on local date d, ascending.
func dayTimes(w Wanted, sets cronSets, loc *time.Location, d calendar.Date) []time.Time {
	if !sets.matchesDate(d) || slices.Contains(w.Weekend, d.Weekday()) || slices.Contains(w.SkipDates, d) {
		return nil
	}
	var out []time.Time
	for h := range 24 {
		if sets.hour&(1<<h) == 0 {
			continue
		}
		for m := range 60 {
			if sets.minute&(1<<m) != 0 {
				out = append(out, wallTimes(loc, d, h, m)...)
			}
		}
	}
	slices.SortFunc(out, time.Time.Compare)
	return slices.CompactFunc(out, time.Time.Equal)
}

func civilDate(t time.Time, loc *time.Location) calendar.Date {
	y, m, d := t.In(loc).Date()
	return calendar.Date{Year: y, Month: m, Day: d}
}

// eachRun calls yield with every run time of w in [from, to), ascending,
// until yield returns false.
func eachRun(w Wanted, from, to time.Time, yield func(time.Time) bool) error {
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return fmt.Errorf("schedule time zone: %w", err)
	}
	if len(w.RunAt) > 0 || w.Cron == "" {
		var all []time.Time
		for _, r := range w.RunAt {
			all = append(all, wallTimes(loc, r.Date, r.Hour, r.Minute)...)
		}
		slices.SortFunc(all, time.Time.Compare)
		all = slices.CompactFunc(all, time.Time.Equal)
		for _, t := range all {
			if !t.Before(from) && t.Before(to) && !yield(t) {
				return nil
			}
		}
		return nil
	}
	sets, err := parseCron(w.Cron)
	if err != nil {
		return err
	}
	for d, last := civilDate(from, loc), civilDate(to, loc); !last.Before(d); d = d.AddDays(1) {
		for _, t := range dayTimes(w, sets, loc, d) {
			if t.Before(from) {
				continue
			}
			if !t.Before(to) || !yield(t) {
				return nil
			}
		}
	}
	return nil
}

// RunTimes returns the times w starts a run in [from, to), ascending and
// de-duplicated, at most limit. truncated is true when more exist. It
// ignores w.Paused; the caller decides. It follows Temporal: every cron
// field must match, a wall time in a spring-forward gap does not fire, and
// one that happens twice fires twice.
func RunTimes(w Wanted, from, to time.Time, limit int) (times []time.Time, truncated bool, err error) {
	err = eachRun(w, from, to, func(t time.Time) bool {
		if len(times) == limit {
			truncated = true
			return false
		}
		times = append(times, t)
		return true
	})
	if err != nil {
		return nil, false, err
	}
	return times, truncated, nil
}

// RunDates returns the local dates in w.Timezone that have at least one run
// in [from, to), ascending.
func RunDates(w Wanted, from, to time.Time) ([]calendar.Date, error) {
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return nil, fmt.Errorf("schedule time zone: %w", err)
	}
	var dates []calendar.Date
	err = eachRun(w, from, to, func(t time.Time) bool {
		if d := civilDate(t, loc); len(dates) == 0 || dates[len(dates)-1] != d {
			dates = append(dates, d)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return dates, nil
}

// CalendarData is a business calendar with its holidays, as loaded for
// computing run times.
type CalendarData struct {
	Name     string
	Weekend  []time.Weekday
	Holidays []calendar.Holiday
	// HolidaysThrough is the last date of the holiday window loaded.
	HolidaysThrough *calendar.Date
}

// LoadCalendar loads the calendar and its holidays from `from` through
// from.AddMonths(Horizon).
func LoadCalendar(ctx context.Context, q *db.Queries, nsID, calID uuid.UUID, from calendar.Date) (CalendarData, error) {
	cal, err := q.GetCalendarByID(ctx, db.GetCalendarByIDParams{NamespaceID: nsID, ID: calID})
	if err != nil {
		return CalendarData{}, fmt.Errorf("get calendar: %w", err)
	}
	to := from.AddMonths(Horizon)
	hs, err := q.ListCalendarHolidays(ctx, db.ListCalendarHolidaysParams{
		NamespaceID: nsID, CalendarID: cal.ID, FromDate: pgDate(from), ToDate: pgDate(to),
	})
	if err != nil {
		return CalendarData{}, fmt.Errorf("list holidays: %w", err)
	}
	holidays := make([]calendar.Holiday, len(hs))
	for i, h := range hs {
		hy, hm, hd := h.Date.Time.Date()
		holidays[i] = calendar.Holiday{Date: calendar.Date{Year: hy, Month: hm, Day: hd}, Name: h.Name}
	}
	return CalendarData{
		Name: cal.Name, Weekend: calendar.ISOWeekdays(cal.WeekendDays), Holidays: holidays, HolidaysThrough: &to,
	}, nil
}

// BuildWanted is the schedule row as Temporal should have it, with the
// run times a calendar implies Horizon months ahead; horizon is when they
// run out (NULL without a calendar). cal is nil when the row has no
// calendar. Holidays before today in the schedule's zone are ignored. It
// does no I/O.
func BuildWanted(row db.JobSchedule, cal *CalendarData, now time.Time) (w Wanted, horizon pgtype.Timestamptz, err error) {
	w = wantedFrom(row)
	if cal == nil {
		if row.CalendarID != nil {
			return w, horizon, errors.New("schedule names a calendar but none was loaded")
		}
		return w, horizon, nil
	}
	loc, err := time.LoadLocation(row.Timezone)
	if err != nil {
		return w, horizon, fmt.Errorf("schedule time zone: %w", err)
	}
	from := civilDate(now, loc)
	to := from.AddMonths(Horizon)
	holidays := make([]calendar.Holiday, 0, len(cal.Holidays))
	for _, h := range cal.Holidays {
		if !h.Date.Before(from) {
			holidays = append(holidays, h)
		}
	}
	end := to.AddDays(1)
	horizon = pgtype.Timestamptz{Time: time.Date(end.Year, end.Month, end.Day, 0, 0, 0, 0, loc), Valid: true}
	if !row.BusinessDayN.Valid {
		w.Weekend = cal.Weekend
		for _, h := range holidays {
			w.SkipDates = append(w.SkipDates, h.Date)
		}
		return w, horizon, nil
	}
	c, err := calendar.New(cal.Weekend, holidays)
	if err != nil {
		return w, horizon, fmt.Errorf("calendar %s: %w", cal.Name, err)
	}
	hour, minute, err := ParseAt(row.BusinessDayAt.String)
	if err != nil {
		return w, horizon, err
	}
	for _, d := range c.NthBusinessDays(int(row.BusinessDayN.Int16), from, to) {
		w.RunAt = append(w.RunAt, LocalTime{Date: d, Hour: hour, Minute: minute})
	}
	return w, horizon, nil
}

// WantedAt loads the row's calendar, from today in the row's zone, and
// builds the schedule Temporal should have. Callers that handle many
// schedules load each calendar once and call BuildWanted instead.
func WantedAt(ctx context.Context, q *db.Queries, row db.JobSchedule, now time.Time) (Wanted, pgtype.Timestamptz, error) {
	if row.CalendarID == nil {
		return BuildWanted(row, nil, now)
	}
	loc, err := time.LoadLocation(row.Timezone)
	if err != nil {
		return wantedFrom(row), pgtype.Timestamptz{}, fmt.Errorf("schedule time zone: %w", err)
	}
	cal, err := LoadCalendar(ctx, q, row.NamespaceID, *row.CalendarID, civilDate(now, loc))
	if err != nil {
		return wantedFrom(row), pgtype.Timestamptz{}, err
	}
	return BuildWanted(row, &cal, now)
}
