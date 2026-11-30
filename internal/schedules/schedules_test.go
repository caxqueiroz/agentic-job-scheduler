package schedules

import (
	"os"
	"strings"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testdb"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/testtemporal"
)

func TestMain(m *testing.M) {
	code := testdb.Run(m)
	testtemporal.Stop()
	os.Exit(code)
}

func TestFromSpec(t *testing.T) {
	tests := []struct {
		name    string
		spec    string
		want    Spec
		ok      bool
		wantErr bool
	}{
		{"no schedule", `{"name":"x"}`, Spec{}, false, false},
		{"null schedule", `{"schedule":null}`, Spec{}, false, false},
		{"defaults", `{"schedule":{"cron":"0  6 * * MON-FRI"}}`, Spec{Cron: "0 6 * * MON-FRI", Timezone: "UTC", Overlap: OverlapSkip}, true, false},
		{"snake and camel", `{"schedule":{"cron":"*/5 * * * *","timezone":"Europe/Lisbon","overlap":"OVERLAP_POLICY_BUFFER_ONE"}}`,
			Spec{Cron: "*/5 * * * *", Timezone: "Europe/Lisbon", Overlap: OverlapBufferOne}, true, false},
		{"explicit skip", `{"schedule":{"cron":"0 0 * * *","overlap":"OVERLAP_POLICY_SKIP"}}`, Spec{Cron: "0 0 * * *", Timezone: "UTC", Overlap: OverlapSkip}, true, false},
		{"allow all by number", `{"schedule":{"cron":"0 0 * * *","overlap":3}}`, Spec{Cron: "0 0 * * *", Timezone: "UTC", Overlap: OverlapAllowAll}, true, false},
		{"four fields", `{"schedule":{"cron":"0 0 * *"}}`, Spec{}, false, true},
		{"empty cron", `{"schedule":{}}`, Spec{}, false, true},
		{"bad characters", `{"schedule":{"cron":"0 0 * * $(x)"}}`, Spec{}, false, true},
		{"unknown time zone", `{"schedule":{"cron":"0 0 * * *","timezone":"Mars/Olympus"}}`, Spec{}, false, true},
		{"local time zone", `{"schedule":{"cron":"0 0 * * *","timezone":"Local"}}`, Spec{}, false, true},
		{"unknown overlap", `{"schedule":{"cron":"0 0 * * *","overlap":"OVERLAP_POLICY_QUEUE"}}`, Spec{}, false, true},
		{"unknown field", `{"schedule":{"cron":"0 0 * * *","jitter":"1s"}}`, Spec{}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := FromSpec([]byte(tt.spec))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if got != tt.want || ok != tt.ok {
				t.Fatalf("FromSpec = %+v, %v; want %+v, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestOverlapMapping(t *testing.T) {
	tests := []struct {
		stored   string
		proto    ajsv1.OverlapPolicy
		temporal enumspb.ScheduleOverlapPolicy
	}{
		{OverlapSkip, ajsv1.OverlapPolicy_OVERLAP_POLICY_SKIP, enumspb.SCHEDULE_OVERLAP_POLICY_SKIP},
		{OverlapBufferOne, ajsv1.OverlapPolicy_OVERLAP_POLICY_BUFFER_ONE, enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE},
		{OverlapAllowAll, ajsv1.OverlapPolicy_OVERLAP_POLICY_ALLOW_ALL, enumspb.SCHEDULE_OVERLAP_POLICY_ALLOW_ALL},
	}
	for _, tt := range tests {
		t.Run(tt.stored, func(t *testing.T) {
			if got := OverlapToProto(tt.stored); got != tt.proto {
				t.Errorf("OverlapToProto = %v, want %v", got, tt.proto)
			}
			got, err := OverlapToTemporal(tt.stored)
			if err != nil || got != tt.temporal {
				t.Errorf("OverlapToTemporal = %v, %v; want %v", got, err, tt.temporal)
			}
		})
	}
	if _, err := OverlapToTemporal("queue"); err == nil {
		t.Error("unknown policy mapped")
	}
}

func TestFromSpecBusinessDay(t *testing.T) {
	tests := []struct {
		name    string
		sched   string
		want    Spec
		wantBD  *BusinessDay
		wantErr string
	}{
		{name: "cron and calendar", sched: `{"cron":"0 5 * * *","timezone":"America/Sao_Paulo","calendar":"br"}`,
			want: Spec{Cron: "0 5 * * *", Timezone: "America/Sao_Paulo", Calendar: "br", Overlap: OverlapSkip}},
		{name: "business day", sched: `{"timezone":"America/Sao_Paulo","calendar":"br","businessDay":{"n":1,"at":"10:00"}}`,
			want: Spec{Timezone: "America/Sao_Paulo", Calendar: "br", Overlap: OverlapSkip}, wantBD: &BusinessDay{N: 1, Hour: 10}},
		{name: "last, default zone", sched: `{"calendar":"br","businessDay":{"n":-1,"at":"23:59"}}`,
			want: Spec{Timezone: "UTC", Calendar: "br", Overlap: OverlapSkip}, wantBD: &BusinessDay{N: -1, Hour: 23, Minute: 59}},
		{name: "both", sched: `{"cron":"0 5 * * *","calendar":"br","businessDay":{"n":1,"at":"10:00"}}`, wantErr: "cron or businessDay, not both"},
		{name: "no calendar", sched: `{"businessDay":{"n":1,"at":"10:00"}}`, wantErr: "businessDay needs a calendar"},
		{name: "neither", sched: `{}`, wantErr: "cron"},
		{name: "n 0", sched: `{"calendar":"br","businessDay":{"n":0,"at":"10:00"}}`, wantErr: "business day 0 out of range"},
		{name: "n 24", sched: `{"calendar":"br","businessDay":{"n":24,"at":"10:00"}}`, wantErr: "business day 24 out of range"},
		{name: "n -24", sched: `{"calendar":"br","businessDay":{"n":-24,"at":"10:00"}}`, wantErr: "business day -24 out of range"},
		{name: "at 24:00", sched: `{"calendar":"br","businessDay":{"n":1,"at":"24:00"}}`, wantErr: "at must be HH:MM"},
		{name: "at 9:00", sched: `{"calendar":"br","businessDay":{"n":1,"at":"9:00"}}`, wantErr: "at must be HH:MM"},
		{name: "at seconds", sched: `{"calendar":"br","businessDay":{"n":1,"at":"10:00:00"}}`, wantErr: "at must be HH:MM"},
		{name: "at empty", sched: `{"calendar":"br","businessDay":{"n":1}}`, wantErr: "at must be HH:MM"},
		{name: "calendar name", sched: `{"cron":"0 5 * * *","calendar":"BR"}`, wantErr: `invalid calendar name "BR"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := FromSpec([]byte(`{"schedule":` + tt.sched + `}`))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || !ok {
				t.Fatalf("FromSpec: %v, ok %v", err, ok)
			}
			bd := got.BusinessDay
			got.BusinessDay = nil
			if got != tt.want {
				t.Fatalf("FromSpec = %+v, want %+v", got, tt.want)
			}
			if (bd == nil) != (tt.wantBD == nil) || (bd != nil && *bd != *tt.wantBD) {
				t.Fatalf("BusinessDay = %+v, want %+v", bd, tt.wantBD)
			}
		})
	}
}

func TestDescribe(t *testing.T) {
	tests := []struct {
		spec Spec
		want string
	}{
		{Spec{Timezone: "America/Sao_Paulo", Calendar: "br", BusinessDay: &BusinessDay{N: 1, Hour: 10}},
			"1st business day of the month at 10:00 (America/Sao_Paulo, calendar br)"},
		{Spec{Timezone: "UTC", Calendar: "br", BusinessDay: &BusinessDay{N: -1, Hour: 18}},
			"last business day of the month at 18:00 (UTC, calendar br)"},
		{Spec{Timezone: "UTC", Calendar: "br", BusinessDay: &BusinessDay{N: -2, Hour: 18}},
			"2nd to last business day of the month at 18:00 (UTC, calendar br)"},
		{Spec{Cron: "0 5 * * *", Timezone: "America/Sao_Paulo", Calendar: "br"},
			"Every day at 05:00, business days only (America/Sao_Paulo, calendar br)"},
		{Spec{Cron: "0 5 * * *", Timezone: "UTC"}, "Every day at 05:00 (UTC)"},
		{Spec{Cron: "0 9 * * MON-FRI", Timezone: "UTC"}, "Weekdays at 09:00 (UTC)"},
	}
	for _, tt := range tests {
		if got := Describe(tt.spec); got != tt.want {
			t.Errorf("Describe = %q, want %q", got, tt.want)
		}
	}
}

// The SDK's business-day fixture reads back as the rule it was written with.
func TestFromSpecSDKFixture(t *testing.T) {
	data, err := os.ReadFile("../../testdata/jobspec/business_day.json")
	if err != nil {
		t.Fatal(err)
	}
	got, ok, err := FromSpec(data)
	if err != nil || !ok {
		t.Fatalf("FromSpec: %v, ok %v", err, ok)
	}
	if got.Calendar != "br" || got.BusinessDay == nil || *got.BusinessDay != (BusinessDay{N: 1, Hour: 10}) || got.Timezone != "America/Sao_Paulo" {
		t.Fatalf("FromSpec = %+v (%+v)", got, got.BusinessDay)
	}
}

func TestCoverageWarning(t *testing.T) {
	through := calendar.Date{Year: 2026, Month: time.December, Day: 31}
	d := func(s string) calendar.Date {
		v, err := calendar.ParseDate(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	const warn = "calendar br has holidays only through 2026-12-31; runs after that ignore holidays"
	tests := []struct {
		name    string
		through *calendar.Date
		today   calendar.Date
		want    string
	}{
		{"61 days before", &through, d("2026-10-31"), ""},
		{"60 days before", &through, d("2026-11-01"), warn},
		{"after", &through, d("2027-01-05"), warn},
		{"never entered", nil, d("2026-11-01"), "calendar br has no holidays entered; runs ignore holidays"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CoverageWarning("br", tt.through, tt.today); got != tt.want {
				t.Fatalf("CoverageWarning = %q, want %q", got, tt.want)
			}
		})
	}
}
