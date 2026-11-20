// Package schedules turns the cron schedules in job specs into Temporal
// Schedules.
//
// Postgres holds the wanted state of each job's schedule (job_schedules).
// Deploys, pause and resume change a row and bump its generation. A Syncer
// applies a row to Temporal while holding the row's lock and then marks that
// generation synced, so syncs of one job never overlap, across API replicas
// too, and the last state written to Temporal is always the newest row. A
// reconciler retries rows whose sync failed.
package schedules

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// Overlap policies stored in job_schedules.overlap.
const (
	OverlapSkip      = "skip"
	OverlapBufferOne = "buffer_one"
	OverlapAllowAll  = "allow_all"
)

// ScheduleID is the ID of a job's Temporal Schedule. It is also the prefix
// of the IDs of the workflows the schedule starts.
func ScheduleID(nsID, jobID uuid.UUID) string {
	return "ajs-" + nsID.String() + "-" + jobID.String()
}

// Spec is a job spec's schedule, validated.
type Spec struct {
	Cron     string
	Timezone string
	Overlap  string // OverlapSkip, OverlapBufferOne or OverlapAllowAll
}

// cronField is the character set of one cron field: numbers, names, ranges,
// lists and steps. Temporal checks the values.
var cronField = regexp.MustCompile(`^[0-9A-Za-z*?/,\-]{1,64}$`)

// FromSpec reads the schedule of a job spec (proto3 JSON). ok is false when
// the spec has none.
func FromSpec(specJSON []byte) (s Spec, ok bool, err error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(specJSON, &doc); err != nil {
		return Spec{}, false, fmt.Errorf("decode spec: %w", err)
	}
	raw, ok := doc["schedule"]
	if !ok || string(raw) == "null" {
		return Spec{}, false, nil
	}
	var pb ajsv1.Schedule
	if err := protojson.Unmarshal(raw, &pb); err != nil {
		return Spec{}, false, fmt.Errorf("schedule: %w", err)
	}
	fields := strings.Fields(pb.GetCron())
	if len(fields) != 5 {
		return Spec{}, false, errors.New("schedule: cron must have 5 fields (minute hour day-of-month month day-of-week)")
	}
	for _, f := range fields {
		if !cronField.MatchString(f) {
			return Spec{}, false, fmt.Errorf("schedule: cron field %q is not valid", f)
		}
	}
	tz := pb.GetTimezone()
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil || tz == "Local" {
		return Spec{}, false, fmt.Errorf("schedule: unknown time zone %q", tz)
	}
	overlap, err := overlapName(pb.GetOverlap())
	if err != nil {
		return Spec{}, false, err
	}
	return Spec{Cron: strings.Join(fields, " "), Timezone: tz, Overlap: overlap}, true, nil
}

func overlapName(p ajsv1.OverlapPolicy) (string, error) {
	switch p {
	case ajsv1.OverlapPolicy_OVERLAP_POLICY_UNSPECIFIED, ajsv1.OverlapPolicy_OVERLAP_POLICY_SKIP:
		return OverlapSkip, nil
	case ajsv1.OverlapPolicy_OVERLAP_POLICY_BUFFER_ONE:
		return OverlapBufferOne, nil
	case ajsv1.OverlapPolicy_OVERLAP_POLICY_ALLOW_ALL:
		return OverlapAllowAll, nil
	default:
		return "", fmt.Errorf("schedule: unknown overlap policy %v", p)
	}
}

// OverlapToProto maps a stored overlap policy to the API enum.
func OverlapToProto(s string) ajsv1.OverlapPolicy {
	switch s {
	case OverlapBufferOne:
		return ajsv1.OverlapPolicy_OVERLAP_POLICY_BUFFER_ONE
	case OverlapAllowAll:
		return ajsv1.OverlapPolicy_OVERLAP_POLICY_ALLOW_ALL
	default:
		return ajsv1.OverlapPolicy_OVERLAP_POLICY_SKIP
	}
}

// OverlapToTemporal maps a stored overlap policy to Temporal's.
func OverlapToTemporal(s string) (enumspb.ScheduleOverlapPolicy, error) {
	switch s {
	case OverlapSkip:
		return enumspb.SCHEDULE_OVERLAP_POLICY_SKIP, nil
	case OverlapBufferOne:
		return enumspb.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE, nil
	case OverlapAllowAll:
		return enumspb.SCHEDULE_OVERLAP_POLICY_ALLOW_ALL, nil
	default:
		return enumspb.SCHEDULE_OVERLAP_POLICY_UNSPECIFIED, fmt.Errorf("unknown overlap policy %q", s)
	}
}

// Wanted is the full state a Temporal Schedule must have.
type Wanted struct {
	ScheduleID   string
	NamespaceID  uuid.UUID
	JobVersionID uuid.UUID
	Cron         string
	Timezone     string
	Overlap      string
	Paused       bool
	Note         string
}
