package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

// calendarNameRE matches the CHECK constraint on calendars.name.
var calendarNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// pgUniqueViolation is Postgres' unique_violation error code.
const (
	pgUniqueViolation     = "23505"
	pgForeignKeyViolation = "23503"
)

// CalendarServer implements ajs.v1.CalendarService.
type CalendarServer struct{ *handlers }

var _ ajsv1connect.CalendarServiceHandler = (*CalendarServer)(nil)

func validCalendarName(name string) error {
	if !calendarNameRE.MatchString(name) {
		return invalidArgument("calendar name must be 1-63 lower-case letters, digits or '-', starting with a letter")
	}
	return nil
}

// weekendDays validates proto weekdays and returns them sorted, without
// duplicates, as stored (ISO numbers). At least one day must stay a
// business day.
func weekendDays(in []ajsv1.Weekday) ([]int16, error) {
	days := make([]int16, 0, len(in))
	weekdays := make([]time.Weekday, 0, len(in))
	for _, w := range in {
		if w < ajsv1.Weekday_WEEKDAY_MONDAY || w > ajsv1.Weekday_WEEKDAY_SUNDAY {
			return nil, invalidArgument("weekend_days: invalid weekday %d", int32(w))
		}
		days = append(days, int16(w))
		weekdays = append(weekdays, time.Weekday(w%7))
	}
	if _, err := calendar.New(weekdays, nil); err != nil {
		return nil, invalidArgument("weekend_days: %v", err)
	}
	slices.Sort(days)
	return slices.Compact(days), nil
}

func dateString(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format(time.DateOnly)
}

func calendarToProto(c db.Calendar, hs []db.CalendarHoliday) *ajsv1.Calendar {
	out := &ajsv1.Calendar{
		Name:            c.Name,
		HolidaysThrough: dateString(c.HolidaysThrough),
		Holidays:        make([]*ajsv1.Holiday, 0, len(hs)),
		CreatedAt:       ts(c.CreatedAt),
		UpdatedAt:       ts(c.UpdatedAt),
	}
	for _, d := range c.WeekendDays {
		out.WeekendDays = append(out.WeekendDays, ajsv1.Weekday(d))
	}
	for _, h := range hs {
		out.Holidays = append(out.Holidays, &ajsv1.Holiday{Date: dateString(h.Date), Name: h.Name})
	}
	return out
}

// calendarByName returns a calendar of the namespace.
func (h *handlers) calendarByName(ctx context.Context, nsID uuid.UUID, name string) (db.Calendar, error) {
	if err := validCalendarName(name); err != nil {
		return db.Calendar{}, err
	}
	c, err := h.q.GetCalendarByName(ctx, db.GetCalendarByNameParams{NamespaceID: nsID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Calendar{}, notFound("calendar")
	}
	if err != nil {
		return db.Calendar{}, h.internalError(ctx, "get calendar failed", err)
	}
	return c, nil
}

// holidays returns a calendar's holidays, of one year or (year 0) all.
func (h *handlers) holidays(ctx context.Context, c db.Calendar, year int32) ([]db.CalendarHoliday, error) {
	from, to := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	if year != 0 {
		if year < 1 || year > 9999 {
			return nil, invalidArgument("year must be 1-9999, or 0 for all")
		}
		from, to = time.Date(int(year), 1, 1, 0, 0, 0, 0, time.UTC), time.Date(int(year), 12, 31, 0, 0, 0, 0, time.UTC)
	}
	hs, err := h.q.ListCalendarHolidays(ctx, db.ListCalendarHolidaysParams{
		NamespaceID: c.NamespaceID, CalendarID: c.ID,
		FromDate: pgtype.Date{Time: from, Valid: true}, ToDate: pgtype.Date{Time: to, Valid: true},
	})
	if err != nil {
		return nil, h.internalError(ctx, "list holidays failed", err)
	}
	return hs, nil
}

// ListCalendars lists calendars by name.
func (s *CalendarServer) ListCalendars(ctx context.Context, req *connect.Request[ajsv1.ListCalendarsRequest]) (*connect.Response[ajsv1.ListCalendarsResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	size, err := pageSize(req.Msg.GetPageSize())
	if err != nil {
		return nil, err
	}
	c, _, err := decodeCursor(req.Msg.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListCalendars(ctx, db.ListCalendarsParams{NamespaceID: p.NamespaceID, AfterName: c.Name, RowLimit: size + 1})
	if err != nil {
		return nil, s.internalError(ctx, "list calendars failed", err)
	}
	resp := &ajsv1.ListCalendarsResponse{Calendars: []*ajsv1.Calendar{}}
	if int32(len(rows)) > size {
		rows = rows[:size]
		resp.NextPageToken = encodeCursor(cursor{Name: rows[len(rows)-1].Name})
	}
	for _, r := range rows {
		resp.Calendars = append(resp.Calendars, calendarToProto(r, nil))
	}
	return connect.NewResponse(resp), nil
}

// GetCalendar returns a calendar with its holidays.
func (s *CalendarServer) GetCalendar(ctx context.Context, req *connect.Request[ajsv1.GetCalendarRequest]) (*connect.Response[ajsv1.GetCalendarResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.calendarByName(ctx, p.NamespaceID, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	hs, err := s.holidays(ctx, c, req.Msg.GetYear())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&ajsv1.GetCalendarResponse{Calendar: calendarToProto(c, hs)}), nil
}

// CreateCalendar creates a calendar with no holidays.
func (s *CalendarServer) CreateCalendar(ctx context.Context, req *connect.Request[ajsv1.CreateCalendarRequest]) (*connect.Response[ajsv1.CreateCalendarResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if err := validCalendarName(req.Msg.GetName()); err != nil {
		return nil, err
	}
	in := req.Msg.GetWeekendDays()
	if len(in) == 0 {
		in = []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_SUNDAY}
	}
	days, err := weekendDays(in)
	if err != nil {
		return nil, err
	}
	c, err := s.q.InsertCalendar(ctx, db.InsertCalendarParams{NamespaceID: p.NamespaceID, Name: req.Msg.GetName(), WeekendDays: days})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New("calendar already exists"))
	}
	if err != nil {
		return nil, s.internalError(ctx, "create calendar failed", err)
	}
	s.logger.InfoContext(ctx, "calendar created", "namespace_id", p.NamespaceID.String(), "calendar", c.Name)
	return connect.NewResponse(&ajsv1.CreateCalendarResponse{Calendar: calendarToProto(c, nil)}), nil
}

// UpdateCalendar changes a calendar's weekend days.
func (s *CalendarServer) UpdateCalendar(ctx context.Context, req *connect.Request[ajsv1.UpdateCalendarRequest]) (*connect.Response[ajsv1.UpdateCalendarResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.calendarByName(ctx, p.NamespaceID, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	days, err := weekendDays(req.Msg.GetWeekendDays())
	if err != nil {
		return nil, err
	}
	var bumped []uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		var err error
		if c, err = q.UpdateCalendarWeekend(ctx, db.UpdateCalendarWeekendParams{NamespaceID: p.NamespaceID, ID: c.ID, WeekendDays: days}); err != nil {
			return err
		}
		if err := businessDaysReachable(ctx, q, c); err != nil {
			return err
		}
		bumped, err = q.BumpCalendarSchedules(ctx, db.BumpCalendarSchedulesParams{NamespaceID: p.NamespaceID, CalendarID: &c.ID})
		return err
	})
	var ce *connect.Error
	if errors.As(err, &ce) {
		return nil, ce
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("calendar")
	}
	if err != nil {
		return nil, s.internalError(ctx, "update calendar failed", err)
	}
	s.syncSchedules(ctx, p.NamespaceID, bumped)
	s.logger.InfoContext(ctx, "calendar updated", "namespace_id", p.NamespaceID.String(), "calendar", c.Name,
		"schedules", len(bumped))
	return connect.NewResponse(&ajsv1.UpdateCalendarResponse{Calendar: calendarToProto(c, nil)}), nil
}

// Limits of one SetHolidays call.
const (
	maxHolidaysPerCall = 400
	maxHolidayRange    = 3660 // days, about ten years
	maxHolidayName     = 100
)

func pgDate(d calendar.Date) pgtype.Date {
	return pgtype.Date{Time: time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC), Valid: true}
}

func parseDateField(field, s string) (calendar.Date, error) {
	d, err := calendar.ParseDate(s)
	if err != nil {
		return calendar.Date{}, invalidArgument("%s: %v", field, err)
	}
	return d, nil
}

func validHolidayName(name string) error {
	if name == "" || utf8.RuneCountInString(name) > maxHolidayName {
		return fmt.Errorf("name must be 1-%d characters", maxHolidayName)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("name must not contain control characters")
	}
	return nil
}

// holidayChange is a checked SetHolidays request.
type holidayChange struct {
	from, to, through calendar.Date
	holidays          []calendar.Holiday
}

func checkSetHolidays(m *ajsv1.SetHolidaysRequest) (holidayChange, error) {
	var c holidayChange
	var err error
	if c.from, err = parseDateField("from", m.GetFrom()); err != nil {
		return c, err
	}
	if c.to, err = parseDateField("to", m.GetTo()); err != nil {
		return c, err
	}
	if c.through, err = parseDateField("holidays_through", m.GetHolidaysThrough()); err != nil {
		return c, err
	}
	if c.to.Before(c.from) {
		return c, invalidArgument("from %s is after to %s", c.from, c.to)
	}
	if c.from.AddDays(maxHolidayRange).Before(c.to) {
		return c, invalidArgument("from %s to %s is more than %d days", c.from, c.to, maxHolidayRange)
	}
	if len(m.GetHolidays()) > maxHolidaysPerCall {
		return c, invalidArgument("%d holidays: at most %d per call", len(m.GetHolidays()), maxHolidaysPerCall)
	}
	seen := make(map[calendar.Date]bool, len(m.GetHolidays()))
	for _, h := range m.GetHolidays() {
		d, err := parseDateField("holiday date", h.GetDate())
		if err != nil {
			return c, err
		}
		if d.Before(c.from) || c.to.Before(d) {
			return c, invalidArgument("holiday %s is outside %s..%s", d, c.from, c.to)
		}
		if seen[d] {
			return c, invalidArgument("holiday %s is listed twice", d)
		}
		seen[d] = true
		if err := validHolidayName(h.GetName()); err != nil {
			return c, invalidArgument("holiday %s: %v", d, err)
		}
		c.holidays = append(c.holidays, calendar.Holiday{Date: d, Name: h.GetName()})
	}
	return c, nil
}

// SetHolidays replaces the holidays between from and to and sets
// holidays_through, in one transaction.
func (s *CalendarServer) SetHolidays(ctx context.Context, req *connect.Request[ajsv1.SetHolidaysRequest]) (*connect.Response[ajsv1.SetHolidaysResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	cal, err := s.calendarByName(ctx, p.NamespaceID, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	ch, err := checkSetHolidays(req.Msg)
	if err != nil {
		return nil, err
	}
	var bumped []uuid.UUID
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if _, err := q.LockCalendar(ctx, db.LockCalendarParams{NamespaceID: p.NamespaceID, ID: cal.ID}); err != nil {
			return fmt.Errorf("lock calendar: %w", err)
		}
		if err := q.DeleteCalendarHolidaysInRange(ctx, db.DeleteCalendarHolidaysInRangeParams{
			NamespaceID: p.NamespaceID, CalendarID: cal.ID, FromDate: pgDate(ch.from), ToDate: pgDate(ch.to),
		}); err != nil {
			return fmt.Errorf("delete holidays: %w", err)
		}
		for _, h := range ch.holidays {
			if err := q.InsertCalendarHoliday(ctx, db.InsertCalendarHolidayParams{
				NamespaceID: p.NamespaceID, CalendarID: cal.ID, Date: pgDate(h.Date), Name: h.Name,
			}); err != nil {
				return fmt.Errorf("insert holiday %s: %w", h.Date, err)
			}
		}
		cal, err = q.SetCalendarHolidaysThrough(ctx, db.SetCalendarHolidaysThroughParams{
			NamespaceID: p.NamespaceID, ID: cal.ID, HolidaysThrough: pgDate(ch.through),
		})
		if err != nil {
			return fmt.Errorf("set holidays_through: %w", err)
		}
		if bumped, err = q.BumpCalendarSchedules(ctx, db.BumpCalendarSchedulesParams{NamespaceID: p.NamespaceID, CalendarID: &cal.ID}); err != nil {
			return fmt.Errorf("bump schedules: %w", err)
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("calendar")
	}
	if err != nil {
		return nil, s.internalError(ctx, "set holidays failed", err)
	}
	hs, err := s.holidays(ctx, cal, 0)
	if err != nil {
		return nil, err
	}
	s.syncSchedules(ctx, p.NamespaceID, bumped)
	s.logger.InfoContext(ctx, "calendar holidays set", "namespace_id", p.NamespaceID.String(), "calendar", cal.Name,
		"from", ch.from.String(), "to", ch.to.String(), "holidays", len(ch.holidays), "schedules", len(bumped))
	return connect.NewResponse(&ajsv1.SetHolidaysResponse{Calendar: calendarToProto(cal, hs)}), nil
}

// DeleteCalendar deletes a calendar and its holidays. A calendar a job's
// current schedule names is failed_precondition.
func (s *CalendarServer) DeleteCalendar(ctx context.Context, req *connect.Request[ajsv1.DeleteCalendarRequest]) (*connect.Response[ajsv1.DeleteCalendarResponse], error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	c, err := s.calendarByName(ctx, p.NamespaceID, req.Msg.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.calendarNotInUse(ctx, p.NamespaceID, c); err != nil {
		return nil, err
	}
	n, err := s.q.DeleteCalendar(ctx, db.DeleteCalendarParams{NamespaceID: p.NamespaceID, ID: c.ID})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgForeignKeyViolation {
		// A deploy naming the calendar landed after the check.
		if err := s.calendarNotInUse(ctx, p.NamespaceID, c); err != nil {
			return nil, err
		}
		// ...and has moved on again since.
		return nil, connect.NewError(connect.CodeAborted, fmt.Errorf("calendar %s changed while it was being deleted; try again", c.Name))
	}
	if err != nil {
		return nil, s.internalError(ctx, "delete calendar failed", err)
	}
	if n == 0 {
		return nil, notFound("calendar")
	}
	s.logger.InfoContext(ctx, "calendar deleted", "namespace_id", p.NamespaceID.String(), "calendar", c.Name)
	return connect.NewResponse(&ajsv1.DeleteCalendarResponse{}), nil
}

// calendarNotInUse is failed_precondition, naming the jobs, while any job's
// current schedule names c; nil otherwise.
func (h *handlers) calendarNotInUse(ctx context.Context, nsID uuid.UUID, c db.Calendar) error {
	names, err := h.q.ListJobNamesUsingCalendar(ctx, db.ListJobNamesUsingCalendarParams{NamespaceID: nsID, CalendarID: &c.ID})
	if err != nil {
		return h.internalError(ctx, "list jobs using calendar failed", err)
	}
	if len(names) == 0 {
		return nil
	}
	const shown = 10
	list := strings.Join(names[:min(len(names), shown)], ", ")
	if len(names) > shown {
		total, err := h.q.CountJobsUsingCalendar(ctx, db.CountJobsUsingCalendarParams{NamespaceID: nsID, CalendarID: &c.ID})
		if err != nil {
			return h.internalError(ctx, "count jobs using calendar failed", err)
		}
		list += fmt.Sprintf(" and %d more", total-shown)
	}
	return connect.NewError(connect.CodeFailedPrecondition,
		fmt.Errorf("calendar %s is used by the schedules of jobs: %s; change their schedules first", c.Name, list))
}

// syncSchedules applies the given jobs' schedule rows after a calendar
// change; failures are left to the reconciler.
func (h *handlers) syncSchedules(ctx context.Context, nsID uuid.UUID, jobIDs []uuid.UUID) {
	for _, id := range jobIDs {
		h.syncSchedule(ctx, nsID, id)
	}
}

// businessDaysReachable is failed_precondition when c's weekend days (as
// just updated) leave a business-day schedule on c without its Nth business
// day in every month: the job would never run.
func businessDaysReachable(ctx context.Context, q *db.Queries, c db.Calendar) error {
	scheds, err := q.ListBusinessDaySchedulesOnCalendar(ctx, db.ListBusinessDaySchedulesOnCalendarParams{NamespaceID: c.NamespaceID, CalendarID: &c.ID})
	if err != nil || len(scheds) == 0 {
		return err
	}
	cal, err := calendar.New(calendar.ISOWeekdays(c.WeekendDays), nil)
	if err != nil {
		return fmt.Errorf("calendar %s: %w", c.Name, err)
	}
	// Sorted by |n|, largest first.
	worst := scheds[0]
	n := int(max(worst.BusinessDayN.Int16, -worst.BusinessDayN.Int16))
	if n <= cal.MaxBusinessDaysInMonth() {
		return nil
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"calendar %s: job %s runs on the %s business day, which these weekend days leave no month with (at most %d); change its schedule first",
		c.Name, worst.Name, calendar.Ordinal(n), cal.MaxBusinessDaysInMonth()))
}
