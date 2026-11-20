package jobspec

import (
	"testing"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// overlapSpec is also in sdk/python/tests/test_definition.py
// (test_overlap_version_matches_go): both SDKs must give it the same version.
const overlapSpec = `{"specFormat":1,"name":"nightly","schedule":{"cron":"0 2 * * *","timezone":"UTC","overlap":"OVERLAP_POLICY_BUFFER_ONE"},"tasks":[{"id":"a","kind":"TASK_KIND_PYTHON","function":"m:a","idempotency":{"mode":"IDEMPOTENCY_MODE_IDEMPOTENT"}}]}`

// overlapSpecVersion is the version of overlapSpec.
const overlapSpecVersion = "sha256:5cfd24537d1021428fd2ca414643bca58598c0b0d5fe7a13ef7fe32d26539e55"

func TestScheduleOverlapDecodes(t *testing.T) {
	tests := []struct {
		name string
		json string
		want ajsv1.OverlapPolicy
	}{
		{"unset", `{"specFormat":1,"schedule":{"cron":"0 2 * * *"}}`, ajsv1.OverlapPolicy_OVERLAP_POLICY_UNSPECIFIED},
		{"skip", `{"specFormat":1,"schedule":{"cron":"0 2 * * *","overlap":"OVERLAP_POLICY_SKIP"}}`, ajsv1.OverlapPolicy_OVERLAP_POLICY_SKIP},
		{"buffer one", `{"specFormat":1,"schedule":{"cron":"0 2 * * *","overlap":"OVERLAP_POLICY_BUFFER_ONE"}}`, ajsv1.OverlapPolicy_OVERLAP_POLICY_BUFFER_ONE},
		{"allow all by number", `{"specFormat":1,"schedule":{"cron":"0 2 * * *","overlap":3}}`, ajsv1.OverlapPolicy_OVERLAP_POLICY_ALLOW_ALL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := Decode([]byte(tt.json))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if got := spec.GetSchedule().GetOverlap(); got != tt.want {
				t.Errorf("overlap = %v, want %v", got, tt.want)
			}
		})
	}
	if _, err := Decode([]byte(`{"specFormat":1,"schedule":{"overlap":"OVERLAP_POLICY_QUEUE"}}`)); err == nil {
		t.Error("unknown overlap policy decoded")
	}
}

func TestScheduleOverlapVersion(t *testing.T) {
	spec, err := Decode([]byte(overlapSpec))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	got, err := ComputeVersion(spec)
	if err != nil {
		t.Fatalf("ComputeVersion: %v", err)
	}
	if got != overlapSpecVersion {
		t.Errorf("version = %s, want %s", got, overlapSpecVersion)
	}

	// An explicit unspecified policy is a default and leaves the version alone.
	plain, err := Decode([]byte(`{"specFormat":1,"name":"n","schedule":{"cron":"0 2 * * *"}}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	explicit, err := Decode([]byte(`{"specFormat":1,"name":"n","schedule":{"cron":"0 2 * * *","overlap":"OVERLAP_POLICY_UNSPECIFIED"}}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	a, err := ComputeVersion(plain)
	if err != nil {
		t.Fatalf("ComputeVersion: %v", err)
	}
	b, err := ComputeVersion(explicit)
	if err != nil {
		t.Fatalf("ComputeVersion: %v", err)
	}
	if a != b {
		t.Errorf("unspecified overlap changed the version: %s != %s", a, b)
	}
}
