// Package calendar holds business calendars: civil dates, weekend days and
// holidays, and the business-day rules schedules are built from. It does no
// I/O and reads no clock, so workflow and API code can both use it.
package calendar

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Date is a civil date with no time zone.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

const dateLayout = "2006-01-02"

// ParseDate parses a strict YYYY-MM-DD date.
func ParseDate(s string) (Date, error) {
	if len(s) != len(dateLayout) {
		return Date{}, fmt.Errorf("invalid date %q: want YYYY-MM-DD", s)
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return Date{}, fmt.Errorf("invalid date %q: want YYYY-MM-DD", s)
	}
	return dateOf(t), nil
}

func dateOf(t time.Time) Date {
	y, m, d := t.Date()
	return Date{Year: y, Month: m, Day: d}
}

func (d Date) utc() time.Time { return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC) }

// String formats the date as YYYY-MM-DD.
func (d Date) String() string { return d.utc().Format(dateLayout) }

// Weekday is the day of the week of d.
func (d Date) Weekday() time.Weekday { return d.utc().Weekday() }

// AddDays returns d moved by n days.
func (d Date) AddDays(n int) Date { return dateOf(d.utc().AddDate(0, 0, n)) }

// AddMonths returns d moved by n months, normalised like time.AddDate.
func (d Date) AddMonths(n int) Date { return dateOf(d.utc().AddDate(0, n, 0)) }

// Before reports whether d is earlier than o.
func (d Date) Before(o Date) bool { return d.utc().Before(o.utc()) }

// Holiday is a named non-business day.
type Holiday struct {
	Date Date
	Name string
}

// Calendar says which days are business days: not a weekend day, not a
// holiday.
type Calendar struct {
	weekend  [7]bool
	holidays map[Date]string
}

// New returns a calendar. At least one weekday must be a business day, and
// holiday dates must be distinct.
func New(weekend []time.Weekday, holidays []Holiday) (*Calendar, error) {
	c := &Calendar{holidays: make(map[Date]string, len(holidays))}
	for _, w := range weekend {
		if w < time.Sunday || w > time.Saturday {
			return nil, fmt.Errorf("invalid weekday %d", w)
		}
		c.weekend[w] = true
	}
	allWeekend := true
	for _, w := range c.weekend {
		allWeekend = allWeekend && w
	}
	if allWeekend {
		return nil, errors.New("every day of the week is a weekend day: no business days")
	}
	for _, h := range holidays {
		if _, dup := c.holidays[h.Date]; dup {
			return nil, fmt.Errorf("holiday %s is listed twice", h.Date)
		}
		c.holidays[h.Date] = h.Name
	}
	return c, nil
}

// ISOWeekdays maps ISO weekday numbers (1 = Monday ... 7 = Sunday), as
// stored, to time.Weekday.
func ISOWeekdays(days []int16) []time.Weekday {
	out := make([]time.Weekday, len(days))
	for i, d := range days {
		out[i] = time.Weekday(d % 7)
	}
	return out
}

// IsBusinessDay reports whether d is neither a weekend day nor a holiday.
func (c *Calendar) IsBusinessDay(d Date) bool {
	if c.weekend[d.Weekday()] {
		return false
	}
	_, holiday := c.holidays[d]
	return !holiday
}

// MaxN bounds the n of NthBusinessDay: no month has more than 23 weekdays.
const MaxN = 23

// ValidN checks an n for NthBusinessDay: 1..23 from the start of the month,
// -1..-23 from its end.
func ValidN(n int) error {
	if n == 0 || n > MaxN || n < -MaxN {
		return fmt.Errorf("business day %d out of range: use 1..%d, or -1..-%d from the end of the month", n, MaxN, MaxN)
	}
	return nil
}

// NthBusinessDay returns the nth business day of the month (n < 0 counts
// from the last day). It returns false when the month has fewer business
// days, or n is invalid.
func (c *Calendar) NthBusinessDay(year int, month time.Month, n int) (Date, bool) {
	if ValidN(n) != nil {
		return Date{}, false
	}
	first := Date{Year: year, Month: month, Day: 1}
	d, step := first, 1
	if n < 0 {
		d, step, n = first.AddDays(-1).AddDays(daysIn(year, month)), -1, -n
	}
	for d.Month == month {
		if c.IsBusinessDay(d) {
			n--
			if n == 0 {
				return d, true
			}
		}
		d = d.AddDays(step)
	}
	return Date{}, false
}

// NthBusinessDays returns the nth business day of each month that falls
// within [from, to], in order. Months without one are skipped.
func (c *Calendar) NthBusinessDays(n int, from, to Date) []Date {
	var out []Date
	y, m := from.Year, from.Month
	for y < to.Year || (y == to.Year && m <= to.Month) {
		if d, ok := c.NthBusinessDay(y, m, n); ok && !d.Before(from) && !to.Before(d) {
			out = append(out, d)
		}
		if m++; m > time.December {
			y, m = y+1, time.January
		}
	}
	return out
}

// MaxBusinessDaysInMonth is the most business days any month can have,
// holidays aside: k open weekdays occur 4 times each, and a 31-day month
// adds 3 more days, all open when k >= 3.
func (c *Calendar) MaxBusinessDaysInMonth() int {
	k := 0
	for _, w := range c.weekend {
		if !w {
			k++
		}
	}
	return 4*k + min(3, k)
}

// Ordinal writes n as 1st, 2nd, 3rd, 4th, ..., 11th, 12th, 13th, 21st.
func Ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

var weekdayNames = map[string]time.Weekday{}

func init() {
	for w := time.Sunday; w <= time.Saturday; w++ {
		name := strings.ToLower(w.String())
		weekdayNames[name] = w
		weekdayNames[name[:3]] = w
	}
}

// ParseWeekday parses a weekday name: "mon".."sun" or the full name, in any
// case.
func ParseWeekday(s string) (time.Weekday, error) {
	w, ok := weekdayNames[strings.ToLower(strings.TrimSpace(s))]
	if !ok {
		return 0, fmt.Errorf("invalid weekday %q: use mon, tue, wed, thu, fri, sat or sun", s)
	}
	return w, nil
}
