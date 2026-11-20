package schedules

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// cronField is one field of a five-field cron expression.
type cronField struct {
	name      string
	low, high int
	names     map[string]int
}

func indexNames(names []string, first int) map[string]int {
	m := make(map[string]int, len(names))
	for i, n := range names {
		m[n] = first + i
	}
	return m
}

// cronFields mirrors CRON_FIELDS in sdk/python/src/ajs/compiler.py, so the
// API accepts exactly the expressions the SDK accepts.
var cronFields = [5]cronField{
	{"minute", 0, 59, nil},
	{"hour", 0, 23, nil},
	{"day of month", 1, 31, nil},
	{"month", 1, 12, indexNames([]string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}, 1)},
	{"day of week", 0, 7, indexNames([]string{"SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT"}, 0)},
}

// ValidateCron checks a five-field cron expression: each comma-separated
// item is "*", a value or a range "a-b" (a <= b), optionally with a step
// "/n" (n >= 1). Values are numbers in the field's range or, for months and
// days of the week, three-letter names. It returns the expression with
// single spaces.
func ValidateCron(expr string) (string, error) {
	fields := strings.Fields(expr)
	if len(fields) != len(cronFields) {
		return "", fmt.Errorf("cron %q must have 5 fields (minute hour day-of-month month day-of-week), got %d", expr, len(fields))
	}
	var problems []string
	for i, text := range fields {
		f := cronFields[i]
		for item := range strings.SplitSeq(text, ",") {
			if err := f.checkItem(item); err != nil {
				problems = append(problems, fmt.Sprintf("%s field %q: %v", f.name, text, err))
			}
		}
	}
	if len(problems) > 0 {
		return "", fmt.Errorf("cron %q: %s", expr, strings.Join(problems, "; "))
	}
	return strings.Join(fields, " "), nil
}

func (f cronField) checkItem(item string) error {
	if item == "" {
		return errors.New("empty list item")
	}
	base, step, hasStep := strings.Cut(item, "/")
	if hasStep {
		if n, ok := digits(step); !ok || n < 1 {
			return fmt.Errorf("step %q must be a whole number of at least 1", step)
		}
	}
	if base == "*" {
		return nil
	}
	startText, endText, isRange := strings.Cut(base, "-")
	start, err := f.value(startText)
	if err != nil {
		return err
	}
	if !isRange {
		return nil
	}
	end, err := f.value(endText)
	if err != nil {
		return err
	}
	if start > end {
		return fmt.Errorf("range %q starts after it ends", base)
	}
	return nil
}

func (f cronField) value(text string) (int, error) {
	if v, ok := f.names[strings.ToUpper(text)]; ok {
		return v, nil
	}
	v, ok := digits(text)
	if !ok {
		return 0, fmt.Errorf("%q is not a number", text)
	}
	if v < f.low || v > f.high {
		return 0, fmt.Errorf("%d is out of range %d-%d", v, f.low, f.high)
	}
	return v, nil
}

// digits parses a non-empty string of ASCII digits.
func digits(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}
