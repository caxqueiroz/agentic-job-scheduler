package schedules

import (
	"fmt"
	"math/bits"
	"strings"
	"time"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

// maxClockTimes is the most "hh:mm" times CronText lists before it falls
// back to the generic sentence.
const maxClockTimes = 4

// maxListed is the most days of the month CronText names one by one.
const maxListed = 3

// textField is one parsed cron field.
type textField struct {
	set  uint64
	all  bool // selects every value of the field
	step int  // n for a lone "*/n" item, else 0
}

func (f textField) values() []int {
	var out []int
	for v := range 64 {
		if f.set&(1<<v) != 0 {
			out = append(out, v)
		}
	}
	return out
}

// single returns the one value the field selects.
func (f textField) single() (int, bool) {
	if bits.OnesCount64(f.set) != 1 {
		return 0, false
	}
	return bits.TrailingZeros64(f.set), true
}

// span returns the first and last value when the field selects one
// unbroken run of at least two values.
func (f textField) span() (lo, hi int, ok bool) {
	v := f.values()
	if len(v) < 2 || v[len(v)-1]-v[0] != len(v)-1 {
		return 0, 0, false
	}
	return v[0], v[len(v)-1], true
}

func parseTextFields(expr string) ([5]textField, bool) {
	var out [5]textField
	sets, err := parseCron(expr)
	if err != nil {
		return out, false
	}
	for i, set := range [5]uint64{sets.minute, sets.hour, sets.dom, sets.month, sets.dow} {
		f := cronFields[i]
		high := f.high
		if i == 4 {
			high = 6 // parseCron folds Sunday's 7 into 0
		}
		var full uint64
		for v := f.low; v <= high; v++ {
			full |= 1 << v
		}
		out[i] = textField{set: set, all: set == full}
	}
	for i, text := range strings.Fields(expr) {
		if n, ok := strings.CutPrefix(text, "*/"); ok {
			if step, ok := digits(n); ok && step > 1 {
				out[i].step = step
			}
		}
	}
	return out, true
}

// CronText writes a cron expression in plain words, e.g. "Weekdays at
// 09:00". The expression must have passed ValidateCron. Shapes without a
// natural phrasing get a sentence built field by field; the result is never
// the raw expression. Day of month and day of week both have to match, as
// in Temporal.
func CronText(expr string) string {
	f, ok := parseTextFields(expr)
	if !ok {
		return "On a custom schedule"
	}
	if s, ok := friendlyText(f); ok {
		return s
	}
	return genericText(f)
}

func friendlyText(f [5]textField) (string, bool) {
	minute, hour, dom, month, dow := f[0], f[1], f[2], f[3], f[4]
	if !dom.all && !dow.all {
		return andDaysText(f)
	}
	_, _, hourSpan := hour.span()
	if hour.all || hour.step > 0 || (hourSpan && (minute.all || minute.step > 0)) {
		return subDayText(f)
	}
	times, ok := clockTimes(minute, hour)
	if !ok {
		if _, single := minute.single(); single && hourSpan {
			return subDayText(f)
		}
		return "", false
	}
	at := " at " + joinWords(times)
	switch {
	case !dow.all && dom.all && month.all:
		return dowSubject(dow) + at, true
	case !dom.all && len(dom.values()) > maxListed:
		return "", false
	case !dom.all && dow.all && month.all:
		return "Every month on the " + joinWords(ordinals(dom.values())) + at, true
	case !dom.all && dow.all:
		m, ok := month.single()
		if !ok {
			return "", false
		}
		return "Every year on " + time.Month(m).String() + " " + joinWords(numbers(dom.values())) + at, true
	case dom.all && dow.all && month.all:
		return "Every day" + at, true
	case dom.all && dow.all:
		return "Every day " + monthPhrase(month) + at, true
	}
	return "", false
}

// subDayText covers schedules that run more than once a day on a pattern.
func subDayText(f [5]textField) (string, bool) {
	minute, hour := f[0], f[1]
	var head string
	switch {
	case minute.all && hour.all:
		head = "Every minute"
	case minute.step > 0 && hour.all:
		head = fmt.Sprintf("Every %d minutes", minute.step)
	case hour.all || hour.step > 0:
		if minute.all || minute.step > 0 {
			return "", false
		}
		head = "Every hour"
		if hour.step > 0 {
			head = fmt.Sprintf("Every %d hours", hour.step)
		}
		head += minuteAt(minute)
	default:
		lo, hi, ok := hour.span()
		if !ok {
			return "", false
		}
		if minute.all || minute.step > 0 {
			head = "Every minute"
			if minute.step > 0 {
				head = fmt.Sprintf("Every %d minutes", minute.step)
			}
			head += fmt.Sprintf(" from %02d:00 to %02d:59", lo, hi)
		} else if m, one := minute.single(); one {
			head = fmt.Sprintf("Every hour from %02d:%02d to %02d:%02d", lo, m, hi, m)
		} else {
			return "", false
		}
	}
	return head + daySuffix(f), true
}

// minuteAt is "", " at minute 30" or " at minutes 0 and 30"; minute 0 alone
// needs no mention.
func minuteAt(minute textField) string {
	vs := minute.values()
	switch {
	case len(vs) == 1 && vs[0] == 0:
		return ""
	case len(vs) == 1:
		return fmt.Sprintf(" at minute %d", vs[0])
	}
	return " at minutes " + joinWords(numbers(vs))
}

// daySuffix is the " on weekdays" style tail of a sub-day schedule.
func daySuffix(f [5]textField) string {
	dom, month, dow := f[2], f[3], f[4]
	var parts []string
	if !dow.all {
		switch {
		case isWeekdays(dow):
			parts = append(parts, "on weekdays")
		case isWeekends(dow):
			parts = append(parts, "on weekends")
		default:
			parts = append(parts, "on "+joinWords(weekdayPhrases(dow)))
		}
	}
	if !dom.all {
		parts = append(parts, "on the "+joinWords(ordinals(dom.values()))+" of the month")
	}
	if !month.all {
		parts = append(parts, monthPhrase(month))
	}
	if len(parts) == 0 {
		return ""
	}
	return " " + strings.Join(parts, " ")
}

// andDaysText covers day of month together with day of week.
func andDaysText(f [5]textField) (string, bool) {
	times, ok := clockTimes(f[0], f[1])
	if !ok || f[1].all || f[1].step > 0 {
		return "", false
	}
	s := "At " + joinWords(times) + " on the " + joinWords(ordinals(f[2].values())) +
		" when it is " + joinWords(withArticle(weekdayNames(f[4])))
	if !f[3].all {
		s += ", " + monthPhrase(f[3])
	}
	return s, true
}

// clockTimes lists the "hh:mm" times of the minute and hour fields.
func clockTimes(minute, hour textField) ([]string, bool) {
	if minute.all || minute.step > 0 || hour.all || hour.step > 0 {
		return nil, false
	}
	var out []string
	for _, h := range hour.values() {
		for _, m := range minute.values() {
			out = append(out, fmt.Sprintf("%02d:%02d", h, m))
		}
	}
	return out, len(out) > 0 && len(out) <= maxClockTimes
}

func isWeekdays(dow textField) bool { return dow.set == 0b0111110 }
func isWeekends(dow textField) bool { return dow.set == 0b1000001 }

// dowSubject is "Weekdays", "Weekends" or "Every Monday and Wednesday".
func dowSubject(dow textField) string {
	switch {
	case isWeekdays(dow):
		return "Weekdays"
	case isWeekends(dow):
		return "Weekends"
	}
	return "Every " + joinWords(weekdayPhrases(dow))
}

func weekdayNames(dow textField) []string {
	var out []string
	for _, v := range weekOrder(dow) {
		out = append(out, time.Weekday(v%7).String())
	}
	return out
}

// weekOrder is the selected days of the week, Monday first, Sunday (as 7)
// last.
func weekOrder(dow textField) []int {
	var out []int
	for _, v := range dow.values() {
		if v != 0 {
			out = append(out, v)
		}
	}
	if dow.set&1 != 0 {
		out = append(out, 7)
	}
	return out
}

// weekdayPhrases is weekdayNames with runs of four or more days written
// "Monday to Thursday".
func weekdayPhrases(dow textField) []string {
	vs := weekOrder(dow)
	var out []string
	for i := 0; i < len(vs); {
		j := i
		for j+1 < len(vs) && vs[j+1] == vs[j]+1 {
			j++
		}
		if j-i >= 3 {
			out = append(out, time.Weekday(vs[i]%7).String()+" to "+time.Weekday(vs[j]%7).String())
			i = j + 1
			continue
		}
		out = append(out, time.Weekday(vs[i]%7).String())
		i++
	}
	return out
}

func withArticle(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "a " + n
	}
	return out
}

// monthPhrase is "from January to March" or "in January and June".
func monthPhrase(month textField) string {
	if lo, hi, ok := month.span(); ok && hi-lo >= 2 {
		return "from " + time.Month(lo).String() + " to " + time.Month(hi).String()
	}
	var names []string
	for _, v := range month.values() {
		names = append(names, time.Month(v).String())
	}
	return "in " + joinWords(names)
}

func ordinals(vs []int) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = calendar.Ordinal(v)
	}
	return out
}

func numbers(vs []int) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = fmt.Sprint(v)
	}
	return out
}

// joinWords joins "a", "a and b", "a, b and c".
func joinWords(words []string) string {
	switch len(words) {
	case 0:
		return ""
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// genericText builds a sentence from each restricted field, e.g. "At minute
// 7 past hours 3 and 15, on days 1–7 of the month".
func genericText(f [5]textField) string {
	minute, hour, dom, month, dow := f[0], f[1], f[2], f[3], f[4]
	var s string
	switch {
	case minute.all:
		s = "Every minute"
	case minute.step > 0:
		s = fmt.Sprintf("Every %d minutes", minute.step)
	default:
		s = "At " + unit("minute", minute.values())
	}
	switch {
	case hour.all:
	case hour.step > 0:
		s += fmt.Sprintf(" of every %d hours", hour.step)
	default:
		s += " past " + unit("hour", hour.values())
	}
	if !dom.all {
		s += ", on " + unit("day", dom.values()) + " of the month"
	}
	if !month.all {
		var names []string
		for _, v := range month.values() {
			names = append(names, time.Month(v).String())
		}
		s += ", in " + joinWords(names)
	}
	if !dow.all {
		s += ", on " + joinWords(weekdayNames(dow))
	}
	return s
}

// unit is "minute 7", "hours 3 and 15" or "days 1–7": a unit word followed
// by its values, with runs of three or more joined by an en dash.
func unit(word string, vs []int) string {
	var parts []string
	for i := 0; i < len(vs); {
		j := i
		for j+1 < len(vs) && vs[j+1] == vs[j]+1 {
			j++
		}
		if j-i >= 2 {
			parts = append(parts, fmt.Sprintf("%d–%d", vs[i], vs[j]))
			i = j + 1
			continue
		}
		parts = append(parts, fmt.Sprint(vs[i]))
		i++
	}
	if len(parts) != 1 || strings.Contains(parts[0], "–") || len(vs) > 1 {
		word += "s"
	}
	return word + " " + joinWords(parts)
}
