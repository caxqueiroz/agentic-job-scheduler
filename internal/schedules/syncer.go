package schedules

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

const maxSyncErrorLength = 2000

// Config tunes a Syncer. Zero values take the defaults.
type Config struct {
	// Timeout bounds the Temporal calls of one sync, and so how long a
	// writer can wait for the row lock. Default 10s.
	Timeout time.Duration
	// BatchSize is the number of schedules per namespace and reconcile
	// pass. Default 100.
	BatchSize int32
	// TombstoneWindow is how long after a delete the reconciler still checks
	// that Temporal has no schedule. Default 1h.
	TombstoneWindow time.Duration
	// Now returns the current time (tests). Default time.Now.
	Now func() time.Time
}

func (c Config) withDefaults() Config {
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 100
	}
	if c.TombstoneWindow <= 0 {
		c.TombstoneWindow = time.Hour
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// Syncer applies job_schedules rows to Temporal. It is the only code that
// writes schedules to Temporal.
type Syncer struct {
	pool   *pgxpool.Pool
	sched  Scheduler
	logger *slog.Logger
	cfg    Config

	syncs metric.Int64Counter
}

// NewSyncer returns a Syncer.
func NewSyncer(pool *pgxpool.Pool, sched Scheduler, logger *slog.Logger, cfg Config) *Syncer {
	meter := otel.Meter("github.com/caxqueiroz/agentic-job-scheduler/internal/schedules")
	syncs, _ := meter.Int64Counter("ajs.schedule.syncs",
		metric.WithDescription("Schedule syncs to Temporal by outcome (applied, deleted, failed)."))
	return &Syncer{pool: pool, sched: sched, logger: logger, cfg: cfg.withDefaults(), syncs: syncs}
}

// Sync applies the job's schedule row to Temporal, waiting for a sync of
// the same job that is in progress. It returns the Temporal error when the
// apply failed; the row then stays unsynced for the reconciler.
func (s *Syncer) Sync(ctx context.Context, nsID, jobID uuid.UUID) error {
	_, err := s.sync(ctx, nsID, jobID, true)
	return err
}

// sync runs in one transaction: lock the row, apply its full state, mark
// that generation synced. Writers change the row only in their own
// transactions, so they wait for the lock and the row cannot change while
// it is applied; whichever sync holds the lock last applies the newest
// generation. With wait false a row locked by another sync is skipped.
func (s *Syncer) sync(ctx context.Context, nsID, jobID uuid.UUID, wait bool) (applied bool, err error) {
	var applyErr error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		var row db.JobSchedule
		var err error
		if wait {
			row, err = q.LockSchedule(ctx, db.LockScheduleParams{NamespaceID: nsID, JobID: jobID})
		} else {
			row, err = q.TryLockSchedule(ctx, db.TryLockScheduleParams{NamespaceID: nsID, JobID: jobID})
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // no schedule, or another replica is syncing it
		}
		if err != nil {
			return fmt.Errorf("lock schedule: %w", err)
		}
		if row.Generation == row.SyncedGeneration {
			return nil
		}
		applied = true
		tctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
		defer cancel()
		outcome := "applied"
		var horizon pgtype.Timestamptz
		if row.Deleted {
			outcome = "deleted"
			applyErr = s.sched.Delete(tctx, row.TemporalScheduleID)
		} else {
			var w Wanted
			if w, horizon, err = s.wanted(ctx, q, row); err != nil {
				return err
			}
			applyErr = s.sched.Apply(tctx, w)
		}
		if applyErr != nil {
			s.count(ctx, "failed")
			s.logger.WarnContext(ctx, "schedule sync failed", "namespace_id", nsID.String(),
				"job_id", jobID.String(), "generation", row.Generation, "error", applyErr)
			return q.RecordScheduleSyncError(ctx, db.RecordScheduleSyncErrorParams{
				NamespaceID: nsID, JobID: jobID, SyncError: truncate(applyErr.Error()),
			})
		}
		if _, err := q.AckScheduleSync(ctx, db.AckScheduleSyncParams{
			NamespaceID: nsID, JobID: jobID, Generation: row.Generation, HorizonUntil: horizon,
		}); err != nil {
			return fmt.Errorf("ack schedule sync: %w", err)
		}
		s.count(ctx, outcome)
		s.logger.InfoContext(ctx, "schedule synced", "namespace_id", nsID.String(), "job_id", jobID.String(),
			"generation", row.Generation, "outcome", outcome, "schedule_id", row.TemporalScheduleID)
		return nil
	})
	if err != nil {
		return applied, fmt.Errorf("sync schedule: %w", err)
	}
	return applied, applyErr
}

// wanted is the full state to apply for row. A schedule with a calendar
// gets its run times (business-day rule) or its skipped days (cron)
// computed from the calendar, from today in the schedule's zone through
// Horizon months ahead; horizon is when they run out (NULL without a
// calendar). It runs under the row's lock: a calendar change bumps the
// row's generation, so it waits for this sync and is applied next.
func (s *Syncer) wanted(ctx context.Context, q *db.Queries, row db.JobSchedule) (w Wanted, horizon pgtype.Timestamptz, err error) {
	w = wantedFrom(row)
	if row.CalendarID == nil {
		return w, horizon, nil
	}
	loc, err := time.LoadLocation(row.Timezone)
	if err != nil {
		return w, horizon, fmt.Errorf("schedule time zone: %w", err)
	}
	cal, err := q.GetCalendarByID(ctx, db.GetCalendarByIDParams{NamespaceID: row.NamespaceID, ID: *row.CalendarID})
	if err != nil {
		return w, horizon, fmt.Errorf("get calendar: %w", err)
	}
	y, m, d := s.cfg.Now().In(loc).Date()
	from := calendar.Date{Year: y, Month: m, Day: d}
	to := from.AddMonths(Horizon)
	hs, err := q.ListCalendarHolidays(ctx, db.ListCalendarHolidaysParams{
		NamespaceID: row.NamespaceID, CalendarID: cal.ID, FromDate: pgDate(from), ToDate: pgDate(to),
	})
	if err != nil {
		return w, horizon, fmt.Errorf("list holidays: %w", err)
	}
	weekend := calendar.ISOWeekdays(cal.WeekendDays)
	holidays := make([]calendar.Holiday, len(hs))
	for i, h := range hs {
		hy, hm, hd := h.Date.Time.Date()
		holidays[i] = calendar.Holiday{Date: calendar.Date{Year: hy, Month: hm, Day: hd}, Name: h.Name}
	}
	end := to.AddDays(1)
	horizon = pgtype.Timestamptz{Time: time.Date(end.Year, end.Month, end.Day, 0, 0, 0, 0, loc), Valid: true}
	if !row.BusinessDayN.Valid {
		w.Weekend = weekend
		for _, h := range holidays {
			w.SkipDates = append(w.SkipDates, h.Date)
		}
		return w, horizon, nil
	}
	c, err := calendar.New(weekend, holidays)
	if err != nil {
		return w, horizon, fmt.Errorf("calendar %s: %w", cal.Name, err)
	}
	hour, minute, err := ParseAt(row.BusinessDayAt.String)
	if err != nil {
		return w, horizon, err
	}
	for _, d := range c.NthBusinessDays(int(row.BusinessDayN.Int16), from, to) {
		w.RunAt = append(w.RunAt, LocalTime{Date: d, Hour: hour, Minute: minute})
	}
	return w, horizon, nil
}

// ParseAt parses a business-day time of day, HH:MM.
func ParseAt(s string) (hour, minute int, err error) {
	m := timeOfDay.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, fmt.Errorf("business day at %q: want HH:MM", s)
	}
	hour, _ = strconv.Atoi(m[1])
	minute, _ = strconv.Atoi(m[2])
	return hour, minute, nil
}

func pgDate(d calendar.Date) pgtype.Date {
	return pgtype.Date{Time: time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC), Valid: true}
}

func wantedFrom(row db.JobSchedule) Wanted {
	return Wanted{
		ScheduleID:   row.TemporalScheduleID,
		NamespaceID:  row.NamespaceID,
		JobVersionID: row.JobVersionID,
		Cron:         row.Cron,
		Timezone:     row.Timezone,
		Overlap:      row.Overlap,
		Paused:       row.Paused,
		Note:         row.PauseNote,
	}
}

// NextTimes asks Temporal for the next times the schedule starts a run.
func (s *Syncer) NextTimes(ctx context.Context, scheduleID string) ([]time.Time, error) {
	tctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	return s.sched.NextTimes(tctx, scheduleID)
}

// checkTombstone removes a schedule Temporal still has for a deleted row:
// a create whose outcome was unknown may have landed after the delete. The
// row is marked checked even when Temporal fails, so one failing tombstone
// never holds back the others; it comes round again in a later pass.
func (s *Syncer) checkTombstone(ctx context.Context, nsID, jobID uuid.UUID) error {
	var checkErr error
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		row, err := q.TryLockSchedule(ctx, db.TryLockScheduleParams{NamespaceID: nsID, JobID: jobID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock schedule: %w", err)
		}
		if !row.Deleted || row.Generation != row.SyncedGeneration {
			return nil
		}
		if err := q.MarkScheduleTombstoneChecked(ctx, db.MarkScheduleTombstoneCheckedParams{NamespaceID: nsID, JobID: jobID}); err != nil {
			return fmt.Errorf("mark tombstone checked: %w", err)
		}
		tctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
		defer cancel()
		exists, err := s.sched.Exists(tctx, row.TemporalScheduleID)
		if err != nil || !exists {
			checkErr = err
			return nil
		}
		s.logger.WarnContext(ctx, "removing a schedule that was deleted", "namespace_id", nsID.String(),
			"job_id", jobID.String(), "schedule_id", row.TemporalScheduleID)
		s.count(ctx, "deleted_again")
		checkErr = s.sched.Delete(tctx, row.TemporalScheduleID)
		return nil
	})
	if err != nil {
		return err
	}
	return checkErr
}

// ReconcileOnce syncs every unsynced schedule once, skipping jobs another
// sync holds, and re-checks recent tombstones. It returns the number of
// schedules it applied.
func (s *Syncer) ReconcileOnce(ctx context.Context) (int, error) {
	q := db.New(s.pool)
	nsIDs, err := q.ListNamespaceIDs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list namespaces: %w", err)
	}
	n := 0
	for _, nsID := range nsIDs {
		if _, err := q.BumpExpiringHorizons(ctx, db.BumpExpiringHorizonsParams{
			NamespaceID: nsID, Before: s.cfg.Now().Add(HorizonRenewBefore),
		}); err != nil {
			return n, fmt.Errorf("renew schedule horizons: %w", err)
		}
		jobs, err := q.ListUnsyncedSchedules(ctx, db.ListUnsyncedSchedulesParams{NamespaceID: nsID, RowLimit: s.cfg.BatchSize})
		if err != nil {
			return n, fmt.Errorf("list unsynced schedules: %w", err)
		}
		for _, jobID := range jobs {
			applied, err := s.sync(ctx, nsID, jobID, false)
			if err != nil {
				continue // logged and recorded in the row
			}
			if applied {
				n++
			}
		}
		dead, err := q.ListRecentScheduleTombstones(ctx, db.ListRecentScheduleTombstonesParams{
			NamespaceID: nsID, Since: s.cfg.Now().Add(-s.cfg.TombstoneWindow), RowLimit: s.cfg.BatchSize,
		})
		if err != nil {
			return n, fmt.Errorf("list schedule tombstones: %w", err)
		}
		for _, jobID := range dead {
			if err := s.checkTombstone(ctx, nsID, jobID); err != nil {
				s.logger.WarnContext(ctx, "schedule tombstone check failed",
					"namespace_id", nsID.String(), "job_id", jobID.String(), "error", err)
			}
		}
	}
	return n, nil
}

// RunReconciler calls ReconcileOnce every interval until ctx is done.
func (s *Syncer) RunReconciler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.ReconcileOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "schedule reconcile pass failed", "error", err)
			}
		}
	}
}

func (s *Syncer) count(ctx context.Context, outcome string) {
	s.syncs.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

func truncate(s string) string {
	if len(s) <= maxSyncErrorLength {
		return s
	}
	return strings.ToValidUTF8(s[:maxSyncErrorLength], "")
}
