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
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/google/uuid"
	enumspb "go.temporal.io/api/enums/v1"
	"google.golang.org/protobuf/encoding/protojson"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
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

// Spec is a job spec's schedule, validated. Exactly one of Cron and
// BusinessDay is set; BusinessDay needs a Calendar.
type Spec struct {
	Cron     string
	Timezone string
	Overlap  string // OverlapSkip, OverlapBufferOne or OverlapAllowAll
	// Calendar names a calendar in the job's namespace; empty means none.
	Calendar    string
	BusinessDay *BusinessDay
}

// BusinessDay is the rule "the Nth business day of the month at
// Hour:Minute" in the schedule's time zone.
type BusinessDay struct {
	N            int
	Hour, Minute int
}

// At is the time of day as HH:MM.
func (b BusinessDay) At() string { return fmt.Sprintf("%02d:%02d", b.Hour, b.Minute) }

var (
	calendarName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	timeOfDay    = regexp.MustCompile(`^([01][0-9]|2[0-3]):([0-5][0-9])$`)
)

func businessDayFrom(pb *ajsv1.BusinessDay) (*BusinessDay, error) {
	if err := calendar.ValidN(int(pb.GetN())); err != nil {
		return nil, fmt.Errorf("schedule: businessDay: %w", err)
	}
	m := timeOfDay.FindStringSubmatch(pb.GetAt())
	if m == nil {
		return nil, fmt.Errorf("schedule: businessDay: at must be HH:MM (00:00 to 23:59), not %q", pb.GetAt())
	}
	// The pattern admits only two-digit numbers in range.
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	return &BusinessDay{N: int(pb.GetN()), Hour: h, Minute: mi}, nil
}

// CoverageWindow is how long before a calendar's holiday list runs out
// schedules on it start warning.
const CoverageWindow = 60

// CoverageWarning warns that the holidays of calendarName run out soon (or
// were never entered), so later runs skip only weekend days. It is "" until
// CoverageWindow days before holidaysThrough.
func CoverageWarning(calendarName string, holidaysThrough *calendar.Date, today calendar.Date) string {
	if holidaysThrough == nil {
		return fmt.Sprintf("calendar %s has no holidays entered; runs ignore holidays", calendarName)
	}
	if today.Before(holidaysThrough.AddDays(-CoverageWindow)) {
		return ""
	}
	return fmt.Sprintf("calendar %s has holidays only through %s; runs after that ignore holidays", calendarName, holidaysThrough)
}

// Describe writes the schedule's rule in words, e.g. "1st business day of
// the month at 10:00 (America/Sao_Paulo, calendar br)" or "Weekdays at 09:00
// (UTC)".
func Describe(s Spec) string {
	if s.Calendar == "" {
		return CronText(s.Cron) + " (" + s.Timezone + ")"
	}
	where := " (" + s.Timezone + ", calendar " + s.Calendar + ")"
	b := s.BusinessDay
	if b == nil {
		return CronText(s.Cron) + ", business days only" + where
	}
	var nth string
	switch {
	case b.N == -1:
		nth = "last"
	case b.N < 0:
		nth = calendar.Ordinal(-b.N) + " to last"
	default:
		nth = calendar.Ordinal(b.N)
	}
	return nth + " business day of the month at " + b.At() + where
}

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
	out := Spec{Calendar: pb.GetCalendar()}
	if out.Calendar != "" && !calendarName.MatchString(out.Calendar) {
		return Spec{}, false, fmt.Errorf("schedule: invalid calendar name %q: use lower-case letters, digits and hyphens, starting with a letter", out.Calendar)
	}
	switch {
	case pb.GetBusinessDay() != nil && pb.GetCron() != "":
		return Spec{}, false, fmt.Errorf("schedule: give cron or businessDay, not both")
	case pb.GetBusinessDay() != nil:
		if out.Calendar == "" {
			return Spec{}, false, fmt.Errorf("schedule: businessDay needs a calendar")
		}
		if out.BusinessDay, err = businessDayFrom(pb.GetBusinessDay()); err != nil {
			return Spec{}, false, err
		}
	default:
		if out.Cron, err = ValidateCron(pb.GetCron()); err != nil {
			return Spec{}, false, fmt.Errorf("schedule: %w", err)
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
	out.Timezone, out.Overlap = tz, overlap
	return out, true, nil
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

	// With a calendar and a cron: the weekend days and the holidays in the
	// horizon on which cron times are skipped (by local date).
	Weekend   []time.Weekday
	SkipDates []calendar.Date
	// With a business-day rule: every run time in the horizon, as local
	// wall-clock times in Timezone. Cron is then empty.
	RunAt []LocalTime
}

// LocalTime is a wall-clock time on a civil date, in a schedule's zone.
type LocalTime struct {
	Date         calendar.Date
	Hour, Minute int
}

// Horizon is how far ahead, in months, run times are computed for
// schedules with a calendar; HorizonRenewBefore is how long before it ends
// the reconciler computes them again.
const (
	Horizon            = 13
	HorizonRenewBefore = 30 * 24 * time.Hour
)
