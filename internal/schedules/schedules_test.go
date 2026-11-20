package schedules

import (
	"os"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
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
