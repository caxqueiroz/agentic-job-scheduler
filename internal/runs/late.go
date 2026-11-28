package runs

import (
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// LateBy writes how late a run is, floored to the minute: "less than a
// minute", "40 min", "2 h 5 min", "3 d 4 h". Every surface shows it as
// "late by <LateBy>".
func LateBy(d time.Duration) string {
	mins := int64(d / time.Minute)
	switch {
	case mins < 1:
		return "less than a minute"
	case mins < 60:
		return fmt.Sprintf("%d min", mins)
	case mins < 24*60:
		return joinUnits(mins/60, "h", mins%60, "min")
	default:
		return joinUnits(mins/(24*60), "d", mins%(24*60)/60, "h")
	}
}

func joinUnits(major int64, majorUnit string, minor int64, minorUnit string) string {
	if minor == 0 {
		return fmt.Sprintf("%d %s", major, majorUnit)
	}
	return fmt.Sprintf("%d %s %d %s", major, majorUnit, minor, minorUnit)
}

// LateDuration is how late a run is: false when it was never late (lateAt is
// null), otherwise finishedAt - lateAt for a finished run and now - lateAt
// for one still going, floored at zero. lateAt is the run's due time.
func LateDuration(lateAt, finishedAt pgtype.Timestamptz, now time.Time) (time.Duration, bool) {
	if !lateAt.Valid {
		return 0, false
	}
	end := now
	if finishedAt.Valid {
		end = finishedAt.Time
	}
	return max(end.Sub(lateAt.Time), 0), true
}
