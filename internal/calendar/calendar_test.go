package calendar

import (
	"testing"
	"time"
)

func mustDate(t *testing.T, s string) Date {
	t.Helper()
	d, err := ParseDate(s)
	if err != nil {
		t.Fatalf("ParseDate(%q): %v", s, err)
	}
	return d
}

func satSun() []time.Weekday { return []time.Weekday{time.Saturday, time.Sunday} }

func TestParseDate(t *testing.T) {
	tests := []struct {
		in      string
		want    Date
		wantErr bool
	}{
		{in: "2026-12-25", want: Date{2026, time.December, 25}},
		{in: "2024-02-29", want: Date{2024, time.February, 29}},
		{in: "2026-2-5", wantErr: true},
		{in: "2026-02-30", wantErr: true},
		{in: "2025-02-29", wantErr: true},
		{in: "26-12-25", wantErr: true},
		{in: "2026-12-25T00:00:00Z", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseDate(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseDate(%q) = %v, want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDate(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ParseDate(%q) = %v, want %v", tt.in, got, tt.want)
			}
			if got.String() != tt.in {
				t.Fatalf("String() = %q, want %q", got.String(), tt.in)
			}
		})
	}
}

func TestDateArithmetic(t *testing.T) {
	d := mustDate(t, "2026-12-31")
	if got := d.AddDays(1).String(); got != "2027-01-01" {
		t.Errorf("AddDays(1) = %s", got)
	}
	if got := d.AddDays(-365).String(); got != "2025-12-31" {
		t.Errorf("AddDays(-365) = %s", got)
	}
	if d.Weekday() != time.Thursday {
		t.Errorf("Weekday = %v, want Thursday", d.Weekday())
	}
	if !mustDate(t, "2026-12-30").Before(d) || d.Before(d) {
		t.Error("Before is wrong")
	}
}

func TestNew(t *testing.T) {
	all := []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday}
	xmas := Holiday{Date: Date{2026, time.December, 25}, Name: "Synthetic Day"}
	tests := []struct {
		name     string
		weekend  []time.Weekday
		holidays []Holiday
		wantErr  bool
	}{
		{name: "default", weekend: satSun(), holidays: []Holiday{xmas}},
		{name: "no weekend", weekend: nil},
		{name: "all weekend", weekend: all, wantErr: true},
		{name: "duplicate holiday", weekend: satSun(), holidays: []Holiday{xmas, xmas}, wantErr: true},
		{name: "bad weekday", weekend: []time.Weekday{7}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(tt.weekend, tt.holidays)
			if (err != nil) != tt.wantErr {
				t.Fatalf("New err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestIsBusinessDay(t *testing.T) {
	c, err := New(satSun(), []Holiday{{Date: Date{2026, time.December, 25}, Name: "Synthetic Day"}})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		day  string
		want bool
	}{
		{"2026-12-24", true},
		{"2026-12-25", false},
		{"2026-12-26", false},
		{"2026-12-27", false},
		{"2026-12-28", true},
	}
	for _, tt := range tests {
		if got := c.IsBusinessDay(mustDate(t, tt.day)); got != tt.want {
			t.Errorf("IsBusinessDay(%s) = %v, want %v", tt.day, got, tt.want)
		}
	}
}

func TestNthBusinessDay(t *testing.T) {
	holidays := []Holiday{
		{Date: Date{2026, time.January, 1}, Name: "Synthetic New Year"},
		{Date: Date{2026, time.February, 7}, Name: "Synthetic Saturday Holiday"},
	}
	satSunCal, err := New(satSun(), holidays)
	if err != nil {
		t.Fatal(err)
	}
	friSatCal, err := New([]time.Weekday{time.Friday, time.Saturday}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		cal    *Calendar
		month  time.Month
		n      int
		want   string
		wantOK bool
	}{
		{name: "first, after a holiday", cal: satSunCal, month: time.January, n: 1, want: "2026-01-02", wantOK: true},
		{name: "fifth, weekend holiday ignored", cal: satSunCal, month: time.February, n: 5, want: "2026-02-06", wantOK: true},
		{name: "last", cal: satSunCal, month: time.February, n: -1, want: "2026-02-27", wantOK: true},
		{name: "does not exist", cal: satSunCal, month: time.February, n: 23, wantOK: false},
		{name: "fri-sat weekend", cal: friSatCal, month: time.March, n: 1, want: "2026-03-01", wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.cal.NthBusinessDay(2026, tt.month, tt.n)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (got %v)", ok, tt.wantOK, got)
			}
			if ok && got.String() != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestValidN(t *testing.T) {
	for _, n := range []int{1, 23, -1, -23} {
		if err := ValidN(n); err != nil {
			t.Errorf("ValidN(%d) = %v, want nil", n, err)
		}
	}
	for _, n := range []int{0, 24, -24} {
		if err := ValidN(n); err == nil {
			t.Errorf("ValidN(%d) = nil, want error", n)
		}
	}
}

func TestParseWeekday(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Weekday
		wantErr bool
	}{
		{in: "sat", want: time.Saturday},
		{in: "Sunday", want: time.Sunday},
		{in: "MON", want: time.Monday},
		{in: "xyz", wantErr: true},
		{in: "", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ParseWeekday(tt.in)
		if (err != nil) != tt.wantErr || (!tt.wantErr && got != tt.want) {
			t.Errorf("ParseWeekday(%q) = %v, %v", tt.in, got, err)
		}
	}
}

func TestNthBusinessDays(t *testing.T) {
	cal, err := New(satSun(), []Holiday{{Date: Date{2027, time.January, 1}, Name: "Synthetic New Year"}})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		n        int
		from, to string
		want     []string
	}{
		{"first, from mid-month", 1, "2026-12-15", "2027-03-31", []string{"2027-01-04", "2027-02-01", "2027-03-01"}},
		{"last", -1, "2027-01-01", "2027-02-28", []string{"2027-01-29", "2027-02-26"}},
		{"23rd skips short months", 23, "2027-01-01", "2027-12-31", []string{"2027-03-31", "2027-12-31"}},
		{"from after to", 1, "2027-02-01", "2027-01-01", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, d := range cal.NthBusinessDays(tt.n, mustDate(t, tt.from), mustDate(t, tt.to)) {
				got = append(got, d.String())
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestMaxBusinessDaysInMonth(t *testing.T) {
	tests := []struct {
		name    string
		weekend []time.Weekday
		want    int
	}{
		{"sat sun", satSun(), 23},
		{"fri sat", []time.Weekday{time.Friday, time.Saturday}, 23},
		{"monday only", []time.Weekday{time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}, 5},
		{"no weekend", nil, 31},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cal, err := New(tt.weekend, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := cal.MaxBusinessDaysInMonth(); got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestOrdinal(t *testing.T) {
	for n, want := range map[int]string{1: "1st", 2: "2nd", 3: "3rd", 4: "4th", 11: "11th", 12: "12th", 13: "13th", 21: "21st", 22: "22nd", 23: "23rd"} {
		if got := Ordinal(n); got != want {
			t.Errorf("Ordinal(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAddMonths(t *testing.T) {
	if got := mustDate(t, "2026-11-25").AddMonths(13).String(); got != "2027-12-25" {
		t.Fatalf("got %s", got)
	}
}
