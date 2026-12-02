package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

const calendarUsage = `usage: ajs calendar <command> [flags]

commands:
  create NAME [--weekend sat,sun]   create a calendar (default weekend: sat,sun)
  list                              list the namespace's calendars
  show NAME [--year YYYY]           show a calendar and its holidays
  set-weekend NAME --weekend D,D    change a calendar's weekend days (none: no weekend)
  holidays set NAME --file PATH (--year YYYY | --from DATE --to DATE) [--through DATE]
                                    replace the holidays of a year or range
  delete NAME                       delete a calendar

Reading needs scope read; every change needs scope admin. Every command
takes --api URL and --json.
`

const calendarHolidaysUsage = `usage: ajs calendar holidays set NAME (--file PATH | --clear) (--year YYYY | --from DATE --to DATE) [--through DATE] [--api URL] [--json]
  Replace the calendar's holidays between --from and --to (or the whole of
  --year) with the ones in --file, and mark the list complete through
  --through (default: the end of the range, or the calendar's current
  date if that is later). Holidays outside the range are
  kept. The file is CSV with date,name lines (a header row is optional), or
  a JSON array of {"date", "name"} when it ends in .json. A file with no
  holidays is refused; --clear removes the range's holidays instead.
`

// calendarCmd runs ajs calendar <command>.
func calendarCmd(ctx context.Context, c *cmdEnv, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		w, code := c.stderr, exitUsage
		if len(args) > 0 {
			w, code = c.stdout, exitOK
		}
		_, _ = fmt.Fprint(w, calendarUsage)
		return code
	}
	sub, rest := args[0], args[1:]
	if sub == "holidays" {
		if len(rest) == 0 || rest[0] != "set" {
			c.usageText = calendarHolidaysUsage
			return c.usageFailure("want: ajs calendar holidays set NAME ...")
		}
		c.name = "calendar holidays set"
		return calendarHolidaysSet(ctx, c, rest[1:])
	}
	run, ok := map[string]func(context.Context, *cmdEnv, []string) int{
		"create":      calendarCreate,
		"list":        calendarList,
		"show":        calendarShow,
		"set-weekend": calendarSetWeekend,
		"delete":      calendarDelete,
	}[sub]
	if !ok {
		c.usageText = calendarUsage
		return c.usageFailure(fmt.Sprintf("unknown calendar command %q", sub))
	}
	c.name = "calendar " + sub
	return run(ctx, c, rest)
}

// parseWeekend turns "fri,sat" into proto weekdays.
func parseWeekend(s string) ([]ajsv1.Weekday, error) {
	var out []ajsv1.Weekday
	for _, part := range strings.Split(s, ",") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		w, err := calendar.ParseWeekday(part)
		if err != nil {
			return nil, err
		}
		iso := int32(w)
		if iso == 0 {
			iso = 7
		}
		out = append(out, ajsv1.Weekday(iso))
	}
	return out, nil
}

func calendarCreate(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarUsage)
	weekend := fs.String("weekend", "sat,sun", "weekend days, e.g. fri,sat")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	days, err := parseWeekend(*weekend)
	if err != nil {
		return c.usageError("--weekend: %v", err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.calendars.CreateCalendar(ctx, connect.NewRequest(&ajsv1.CreateCalendarRequest{Name: pos[0], WeekendDays: days}))
	if err != nil {
		return c.fail(err)
	}
	return c.printCalendar(calendarFromProto(resp.Msg.GetCalendar()), false)
}

func calendarSetWeekend(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarUsage)
	weekend := fs.String("weekend", "", "weekend days, e.g. fri,sat, or none")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "weekend" })
	if !given {
		return c.usageError("--weekend is required (use --weekend none for no weekend days)")
	}
	if strings.EqualFold(strings.TrimSpace(*weekend), "none") {
		*weekend = ""
	}
	days, err := parseWeekend(*weekend)
	if err != nil {
		return c.usageError("--weekend: %v", err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: pos[0], WeekendDays: days}))
	if err != nil {
		return c.fail(err)
	}
	return c.printCalendar(calendarFromProto(resp.Msg.GetCalendar()), false)
}

func calendarList(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	v := calendarsView{Calendars: []calendarView{}}
	token := ""
	for {
		resp, err := cl.calendars.ListCalendars(ctx, connect.NewRequest(&ajsv1.ListCalendarsRequest{PageToken: token}))
		if err != nil {
			return c.fail(err)
		}
		for _, cal := range resp.Msg.GetCalendars() {
			v.Calendars = append(v.Calendars, calendarFromProto(cal))
		}
		if token = resp.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	if c.json {
		c.printJSON(v)
	} else {
		writeCalendars(c.stdout, v)
	}
	return exitOK
}

func calendarShow(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarUsage)
	year := fs.Int("year", 0, "only this year's holidays")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	if *year < 0 || *year > 9999 {
		return c.usageError("--year must be a four-digit year")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.calendars.GetCalendar(ctx, connect.NewRequest(&ajsv1.GetCalendarRequest{Name: pos[0], Year: int32(*year)}))
	if err != nil {
		return c.fail(err)
	}
	return c.printCalendar(calendarFromProto(resp.Msg.GetCalendar()), true)
}

func calendarHolidaysSet(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarHolidaysUsage)
	file := fs.String("file", "", "CSV (date,name) or JSON file of holidays")
	year := fs.String("year", "", "replace the holidays of this year")
	from := fs.String("from", "", "first date of the range, YYYY-MM-DD")
	to := fs.String("to", "", "last date of the range, YYYY-MM-DD")
	through := fs.String("through", "", "the list is complete through this date (default: the end of the range)")
	clearRange := fs.Bool("clear", false, "remove every holiday in the range, instead of --file")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	switch {
	case *file != "" && *clearRange:
		return c.usageError("give --file or --clear, not both")
	case *file == "" && !*clearRange:
		return c.usageError("--file is required (or --clear to remove the range's holidays)")
	}
	switch {
	case *year != "" && (*from != "" || *to != ""):
		return c.usageError("give --year or --from and --to, not both")
	case *year != "":
		y, err := strconv.Atoi(*year)
		if err != nil || len(*year) != 4 || y < 1 {
			return c.usageError("--year must be a four-digit year")
		}
		*from, *to = fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y)
	case *from == "" || *to == "":
		return c.usageError("give --year, or both --from and --to")
	}
	var holidays []*ajsv1.Holiday
	if !*clearRange {
		data, err := os.ReadFile(*file)
		if err != nil {
			return c.fail(fmt.Errorf("read %s: %w", *file, err))
		}
		if holidays, err = parseHolidays(*file, data); err != nil {
			return c.fail(usageErr("%s: %v", *file, err))
		}
		// An empty file would remove every holiday in the range; a wrong
		// file must not do that by accident.
		if len(holidays) == 0 {
			return c.fail(usageErr("%s has no holidays: to remove the range's holidays, use --clear instead of --file", *file))
		}
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	if *through == "" {
		// Default: the end of the range, but never earlier than what the
		// calendar already says, so fixing a past year keeps later coverage.
		cur, err := cl.calendars.GetCalendar(ctx, connect.NewRequest(&ajsv1.GetCalendarRequest{Name: pos[0], Year: 1}))
		if err != nil {
			return c.fail(err)
		}
		*through = *to
		// YYYY-MM-DD strings compare in date order.
		if t := cur.Msg.GetCalendar().GetHolidaysThrough(); t > *through {
			*through = t
		}
	}
	resp, err := cl.calendars.SetHolidays(ctx, connect.NewRequest(&ajsv1.SetHolidaysRequest{
		Name: pos[0], From: *from, To: *to, Holidays: holidays, HolidaysThrough: *through,
	}))
	if err != nil {
		return c.fail(err)
	}
	return c.printCalendar(calendarFromProto(resp.Msg.GetCalendar()), false)
}

func calendarDelete(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(calendarUsage)
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	if _, err := cl.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: pos[0]})); err != nil {
		return c.fail(err)
	}
	if c.json {
		c.printJSON(map[string]string{"deleted": pos[0]})
	} else {
		_, _ = fmt.Fprintf(c.stdout, "deleted calendar %s\n", pos[0])
	}
	return exitOK
}

// ---- output -------------------------------------------------------------

type holidayView struct {
	Date string `json:"date"`
	Name string `json:"name"`
}

type calendarView struct {
	Name            string        `json:"name"`
	WeekendDays     []string      `json:"weekend_days"`
	HolidaysThrough string        `json:"holidays_through"`
	Holidays        []holidayView `json:"holidays,omitempty"`
	UpdatedAt       string        `json:"updated_at"`
}

type calendarsView struct {
	Calendars []calendarView `json:"calendars"`
}

var weekdayShort = map[ajsv1.Weekday]string{
	ajsv1.Weekday_WEEKDAY_MONDAY: "Mon", ajsv1.Weekday_WEEKDAY_TUESDAY: "Tue", ajsv1.Weekday_WEEKDAY_WEDNESDAY: "Wed",
	ajsv1.Weekday_WEEKDAY_THURSDAY: "Thu", ajsv1.Weekday_WEEKDAY_FRIDAY: "Fri", ajsv1.Weekday_WEEKDAY_SATURDAY: "Sat",
	ajsv1.Weekday_WEEKDAY_SUNDAY: "Sun",
}

func calendarFromProto(c *ajsv1.Calendar) calendarView {
	v := calendarView{Name: c.GetName(), WeekendDays: []string{}, HolidaysThrough: c.GetHolidaysThrough()}
	for _, w := range c.GetWeekendDays() {
		v.WeekendDays = append(v.WeekendDays, weekdayShort[w])
	}
	for _, h := range c.GetHolidays() {
		v.Holidays = append(v.Holidays, holidayView{Date: h.GetDate(), Name: h.GetName()})
	}
	if c.GetUpdatedAt() != nil {
		v.UpdatedAt = c.GetUpdatedAt().AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	return v
}

func (c *cmdEnv) printCalendar(v calendarView, withHolidays bool) int {
	if c.json {
		c.printJSON(v)
		return exitOK
	}
	writeCalendar(c.stdout, v, withHolidays)
	return exitOK
}

func weekendText(v calendarView) string {
	if len(v.WeekendDays) == 0 {
		return "none"
	}
	return strings.Join(v.WeekendDays, ", ")
}

func coverageText(v calendarView) string {
	if v.HolidaysThrough == "" {
		return "holidays not entered yet"
	}
	return "holidays entered through " + v.HolidaysThrough
}

func writeCalendar(w io.Writer, v calendarView, withHolidays bool) {
	_, _ = fmt.Fprintf(w, "calendar %s\n  weekend: %s\n  %s\n", v.Name, weekendText(v), coverageText(v))
	if !withHolidays {
		return
	}
	if len(v.Holidays) == 0 {
		_, _ = fmt.Fprintln(w, "  no holidays")
		return
	}
	_, _ = fmt.Fprintln(w)
	for _, h := range v.Holidays {
		day := "   "
		if d, err := calendar.ParseDate(h.Date); err == nil {
			day = d.Weekday().String()[:3]
		}
		_, _ = fmt.Fprintf(w, "  %s  %s  %s\n", h.Date, day, oneLine(h.Name))
	}
}

func writeCalendars(w io.Writer, v calendarsView) {
	if len(v.Calendars) == 0 {
		_, _ = fmt.Fprintln(w, "no calendars")
		return
	}
	for _, cal := range v.Calendars {
		_, _ = fmt.Fprintf(w, "%-20s  weekend %-15s  %s\n", cal.Name, weekendText(cal), coverageText(cal))
	}
}
