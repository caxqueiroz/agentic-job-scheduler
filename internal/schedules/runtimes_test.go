package schedules

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

func utc(s string) time.Time {
	t, err := time.Parse("2006-01-02T15:04Z", s)
	if err != nil {
		panic(err)
	}
	return t
}

func utcs(ss ...string) []time.Time {
	out := make([]time.Time, len(ss))
	for i, s := range ss {
		out[i] = utc(s)
	}
	return out
}

func date(s string) calendar.Date {
	d, err := calendar.ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestRunTimes(t *testing.T) {
	from := utc("2026-12-01T00:00Z")
	week := from.AddDate(0, 0, 7)
	tests := []struct {
		name          string
		w             Wanted
		from, to      time.Time
		max           int
		want          []time.Time // exact, when set
		wantN         int         // count, when want is nil
		wantFirst     []time.Time // prefix, when want is nil
		wantTruncated bool
		wantErr       bool
	}{
		{
			name: "every 15 minutes at 09", w: Wanted{Cron: "*/15 9 * * *", Timezone: "UTC"},
			from: from, to: week, max: 200, wantN: 28, wantFirst: utcs("2026-12-01T09:00Z", "2026-12-01T09:15Z"),
		},
		{
			name: "weekdays in Sao Paulo", w: Wanted{Cron: "0 9 * * MON-FRI", Timezone: "America/Sao_Paulo"},
			from: from, to: week, max: 200, wantN: 5, wantFirst: utcs("2026-12-01T12:00Z"),
		},
		{
			name: "day of week 7 is Sunday", w: Wanted{Cron: "0 0 * * 7", Timezone: "UTC"},
			from: from, to: week, max: 200, want: utcs("2026-12-06T00:00Z"),
		},
		{
			name: "day of month and day of week must both match", w: Wanted{Cron: "0 9 1 * MON", Timezone: "UTC"},
			from: from, to: from.AddDate(0, 0, 70), max: 200, want: utcs("2027-02-01T09:00Z"),
		},
		{
			name: "calendar skips weekend and holidays",
			w: Wanted{
				Cron: "0 10 * * *", Timezone: "UTC",
				Weekend:   []time.Weekday{time.Saturday, time.Sunday},
				SkipDates: []calendar.Date{date("2026-12-03")},
			},
			from: from, to: week, max: 200,
			want: utcs("2026-12-01T10:00Z", "2026-12-02T10:00Z", "2026-12-04T10:00Z", "2026-12-07T10:00Z"),
		},
		{
			name: "business day times",
			w: Wanted{Timezone: "America/Sao_Paulo", RunAt: []LocalTime{
				{Date: date("2026-12-01"), Hour: 10}, {Date: date("2027-01-04"), Hour: 10},
			}},
			from: from, to: from.AddDate(0, 0, 31), max: 200, want: utcs("2026-12-01T13:00Z"),
		},
		{
			name: "cap", w: Wanted{Cron: "* * * * *", Timezone: "UTC"},
			from: from, to: from.AddDate(0, 0, 1), max: 200, wantN: 200, wantTruncated: true,
		},
		{
			name: "exactly max is not truncated", w: Wanted{Cron: "0 * * * *", Timezone: "UTC"},
			from: from, to: from.AddDate(0, 0, 1), max: 24, wantN: 24,
		},
		{
			name: "spring forward gap does not fire", w: Wanted{Cron: "30 2 * * *", Timezone: "America/New_York"},
			from: utc("2026-03-07T00:00Z"), to: utc("2026-03-10T00:00Z"), max: 200,
			want: utcs("2026-03-07T07:30Z", "2026-03-09T06:30Z"),
		},
		{
			name: "fall back hour fires twice", w: Wanted{Cron: "30 1 * * *", Timezone: "America/New_York"},
			from: utc("2026-10-31T00:00Z"), to: utc("2026-11-03T00:00Z"), max: 200,
			want: utcs("2026-10-31T05:30Z", "2026-11-01T05:30Z", "2026-11-01T06:30Z", "2026-11-02T06:30Z"),
		},
		{
			name: "business day in the gap does not fire",
			w: Wanted{Timezone: "America/New_York", RunAt: []LocalTime{
				{Date: date("2026-03-08"), Hour: 2, Minute: 30},
			}},
			from: utc("2026-03-07T00:00Z"), to: utc("2026-03-10T00:00Z"), max: 200, want: nil,
		},
		{
			name: "business day in the fall back hour fires twice",
			w: Wanted{Timezone: "America/New_York", RunAt: []LocalTime{
				{Date: date("2026-11-01"), Hour: 1, Minute: 30},
			}},
			from: utc("2026-10-31T00:00Z"), to: utc("2026-11-03T00:00Z"), max: 200,
			want: utcs("2026-11-01T05:30Z", "2026-11-01T06:30Z"),
		},
		{
			name: "window start is inclusive and end exclusive", w: Wanted{Cron: "0 * * * *", Timezone: "UTC"},
			from: utc("2026-12-01T10:00Z"), to: utc("2026-12-01T12:00Z"), max: 200,
			want: utcs("2026-12-01T10:00Z", "2026-12-01T11:00Z"),
		},
		{
			name: "month names are case-insensitive", w: Wanted{Cron: "0 0 1 jan,Feb *", Timezone: "UTC"},
			from: from, to: from.AddDate(0, 3, 0), max: 200, want: utcs("2027-01-01T00:00Z", "2027-02-01T00:00Z"),
		},
		{
			name: "invalid zone", w: Wanted{Cron: "0 9 * * *", Timezone: "Mars/Base"},
			from: from, to: week, max: 200, wantErr: true,
		},
		{
			name: "invalid cron", w: Wanted{Cron: "61 9 * * *", Timezone: "UTC"},
			from: from, to: week, max: 200, wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, truncated, err := RunTimes(tt.w, tt.from, tt.to, tt.max)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if truncated != tt.wantTruncated {
				t.Errorf("truncated = %v, want %v", truncated, tt.wantTruncated)
			}
			if tt.wantErr {
				return
			}
			if tt.wantN > 0 {
				if len(got) != tt.wantN {
					t.Fatalf("got %d times, want %d", len(got), tt.wantN)
				}
				for i, w := range tt.wantFirst {
					if !got[i].Equal(w) {
						t.Errorf("time %d = %v, want %v", i, got[i].UTC(), w)
					}
				}
			} else if !slices.EqualFunc(got, tt.want, time.Time.Equal) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			if !slices.IsSortedFunc(got, time.Time.Compare) {
				t.Errorf("times not ascending: %v", got)
			}
		})
	}
}

func TestRunDates(t *testing.T) {
	from := utc("2026-12-01T00:00Z")
	tests := []struct {
		name     string
		w        Wanted
		from, to time.Time
		want     []string
	}{
		{
			name: "every minute", w: Wanted{Cron: "* * * * *", Timezone: "UTC"},
			from: from, to: utc("2026-12-04T00:00Z"), want: []string{"2026-12-01", "2026-12-02", "2026-12-03"},
		},
		{
			name: "weekend skipped",
			w:    Wanted{Cron: "0 9 * * *", Timezone: "UTC", Weekend: []time.Weekday{time.Saturday, time.Sunday}},
			from: from, to: utc("2026-12-08T00:00Z"),
			want: []string{"2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-07"},
		},
		{
			name: "local date, not UTC date", w: Wanted{Cron: "30 22 * * *", Timezone: "America/Sao_Paulo"},
			from: utc("2026-12-01T03:00Z"), to: utc("2026-12-03T03:00Z"), want: []string{"2026-12-01", "2026-12-02"},
		},
		{
			name: "business day", w: Wanted{Timezone: "UTC", RunAt: []LocalTime{{Date: date("2026-12-01"), Hour: 10}}},
			from: from, to: utc("2026-12-08T00:00Z"), want: []string{"2026-12-01"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RunDates(tt.w, tt.from, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			var strs []string
			for _, d := range got {
				strs = append(strs, d.String())
			}
			if !slices.Equal(strs, tt.want) {
				t.Fatalf("got %v, want %v", strs, tt.want)
			}
		})
	}
}

func TestBuildWantedRequiresLoadedCalendar(t *testing.T) {
	calID := uuid.New()
	now := utc("2026-01-05T10:00Z")
	row := db.JobSchedule{Cron: "0 9 * * *", Timezone: "UTC", Overlap: "skip"}

	if _, _, err := BuildWanted(row, nil, now); err != nil {
		t.Errorf("no calendar named, none loaded: %v", err)
	}
	row.CalendarID = &calID
	if _, _, err := BuildWanted(row, nil, now); err == nil {
		t.Error("calendar named but not loaded: want an error, got nil")
	}
	if _, _, err := BuildWanted(row, &CalendarData{Name: "x"}, now); err != nil {
		t.Errorf("calendar loaded: %v", err)
	}
}
