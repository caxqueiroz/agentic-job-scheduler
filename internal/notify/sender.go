package notify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/caxqueiroz/agentic-job-scheduler/gen/db"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/schedules"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

// Outbox row statuses the sender writes. They are the outcome names.
const (
	statusSent    = OutcomeSent
	statusFailed  = OutcomeFailed
	statusDropped = OutcomeDropped
)

const (
	firstBackoff = 30 * time.Second
	maxBackoff   = 30 * time.Minute
	// readTimeout bounds the reads (and a drop's write) before a post.
	readTimeout = 5 * time.Second
	// writeTimeout bounds recording a post's outcome, also after shutdown
	// began.
	writeTimeout = 5 * time.Second
	// leaseMargin is the slack left in the lease after a row's work is done.
	leaseMargin = 10 * time.Second
	// leaseReserve is the lease a claimed row must still have for its post to
	// start: the reads, the post, the outcome write and the margin. With
	// less, the outcome could be written after another sender claimed the
	// row again and posted it a second time.
	leaseReserve = readTimeout + postTimeout + writeTimeout + leaseMargin
	// minLease is the shortest Lease: the reserve plus as much again to work
	// the batch in, so a claimed row always has a post's worth of lease.
	minLease = 2 * leaseReserve
)

// WebhookAAD is the additional data a namespace's webhook URL is sealed
// with: the namespace ID's 16 bytes. A sealed URL copied to another
// namespace's row does not open.
func WebhookAAD(namespaceID uuid.UUID) []byte {
	return namespaceID[:]
}

// SenderConfig tunes the Sender. Zero values take the defaults.
type SenderConfig struct {
	// UIURL is the base of run links in messages; empty omits the link.
	UIURL string
	// Interval between send passes (default 5s).
	Interval time.Duration
	// Batch is the most alerts claimed per namespace per pass (default 20).
	Batch int
	// Lease is how long a claimed alert is kept from other senders (default
	// 2m, at least 1m: a shorter one is raised to 1m). A post starts only
	// while 30 s of its lease are left, for the reads, the post, the
	// outcome write and a margin.
	Lease time.Duration
	// GiveUpAfter is how long after it was queued an alert is failed
	// instead of sent (default 24h).
	GiveUpAfter time.Duration
	// CoverageEvery is the interval between calendar coverage passes
	// (default 1h).
	CoverageEvery time.Duration
	// Now defaults to time.Now.
	Now func() time.Time
	// Metrics counts alerts; nil records nothing.
	Metrics *Metrics
	// OnPass, when set, is called after each send pass that returned no
	// error, with Interval.
	OnPass func(ctx context.Context, interval time.Duration)
}

// Sender sends the alert outbox to Slack and queues calendar coverage
// alerts. Many API replicas may run one: a claimed alert is leased, so each
// is posted by one sender. Logs carry IDs, the event and the HTTP status,
// never the webhook URL or the message text.
type Sender struct {
	q      *db.Queries
	box    *secretbox.Box
	slack  Slack
	logger *slog.Logger
	cfg    SenderConfig
}

// NewSender returns a Sender. box opens the stored webhook URLs.
func NewSender(pool *pgxpool.Pool, box *secretbox.Box, slack Slack, logger *slog.Logger, cfg SenderConfig) *Sender {
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.Batch <= 0 {
		cfg.Batch = 20
	}
	if cfg.Lease <= 0 {
		cfg.Lease = 2 * time.Minute
	}
	cfg.Lease = max(cfg.Lease, minLease)
	if cfg.GiveUpAfter <= 0 {
		cfg.GiveUpAfter = 24 * time.Hour
	}
	if cfg.CoverageEvery <= 0 {
		cfg.CoverageEvery = time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Sender{q: db.New(pool), box: box, slack: slack, logger: logger, cfg: cfg}
}

// Run sends due alerts every Interval and checks calendar coverage every
// CoverageEvery, both once at start, until ctx ends. Errors are logged and
// the loop goes on.
func (s *Sender) Run(ctx context.Context) {
	send := time.NewTicker(s.cfg.Interval)
	defer send.Stop()
	coverage := time.NewTicker(s.cfg.CoverageEvery)
	defer coverage.Stop()
	s.coveragePass(ctx)
	s.sendPass(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-coverage.C:
			s.coveragePass(ctx)
		case <-send.C:
			s.sendPass(ctx)
		}
	}
}

func (s *Sender) sendPass(ctx context.Context) {
	if _, err := s.SendOnce(ctx); err != nil {
		if ctx.Err() == nil {
			s.logger.WarnContext(ctx, "notification send pass failed", "error", err)
		}
		return
	}
	if s.cfg.OnPass != nil {
		s.cfg.OnPass(ctx, s.cfg.Interval)
	}
}

func (s *Sender) coveragePass(ctx context.Context) {
	if _, err := s.CheckCoverageOnce(ctx); err != nil && ctx.Err() == nil {
		s.logger.WarnContext(ctx, "calendar coverage pass failed", "error", err)
	}
}

// SendOnce claims the due alerts of each namespace and sends them. It
// returns how many were posted successfully. An error on one alert is
// logged and the pass goes on; the alert is tried again when its lease
// ends.
func (s *Sender) SendOnce(ctx context.Context) (sent int, err error) {
	nsIDs, err := s.q.ListNotificationNamespaces(ctx, s.cfg.Now())
	if err != nil {
		return 0, fmt.Errorf("list notification namespaces: %w", err)
	}
	for _, nsID := range nsIDs {
		if err := ctx.Err(); err != nil {
			return sent, err
		}
		now := s.cfg.Now()
		rows, err := s.q.ClaimDueNotifications(ctx, db.ClaimDueNotificationsParams{
			NamespaceID: nsID, Now: now, LeaseUntil: now.Add(s.cfg.Lease), RowLimit: int32(s.cfg.Batch), //nolint:gosec // small config value
		})
		if err != nil {
			return sent, fmt.Errorf("claim notifications: %w", err)
		}
		for _, n := range rows {
			// Once ctx ends no new post starts; the rest are claimed again
			// when their lease ends.
			if err := ctx.Err(); err != nil {
				return sent, err
			}
			// Leave this row and the rest to be claimed again rather than
			// post one another sender may claim before its outcome is
			// written. The claim set next_attempt_at to the lease end.
			if n.NextAttemptAt.Sub(s.cfg.Now()) < leaseReserve {
				break
			}
			ok, err := s.send(ctx, n)
			if err != nil {
				if ctx.Err() != nil {
					return sent, ctx.Err()
				}
				s.logger.WarnContext(ctx, "notification send failed", s.attrs(n, 0, errAttr(err)...)...)
				continue
			}
			if ok {
				sent++
			}
		}
	}
	return sent, nil
}

// send works one claimed alert to its next state and reports whether it
// was posted successfully and recorded as sent by this claim.
func (s *Sender) send(ctx context.Context, n db.Notification) (sent bool, err error) {
	// The reads before the post, and the write when the alert ends there,
	// are bounded so they cannot eat the lease the post needs.
	readCtx, cancelRead := context.WithTimeout(ctx, readTimeout)
	defer cancelRead()
	if s.expired(n) {
		_, err := s.finish(readCtx, n, statusFailed, 0, "notification given up")
		return false, err
	}
	settings, err := s.q.GetNotificationSettings(readCtx, n.NamespaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		_, err := s.finish(readCtx, n, statusDropped, 0, "notification dropped: no settings")
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("get notification settings: %w", err)
	}
	url, err := s.box.Open(settings.SlackUrlSealed, WebhookAAD(n.NamespaceID))
	if err != nil {
		s.logger.WarnContext(ctx, "cannot open the slack webhook", "notification_id", n.ID.String())
		_, err := s.finish(readCtx, n, statusFailed, 0, "")
		return false, err
	}
	text, found, err := s.text(readCtx, n)
	if err != nil {
		return false, err
	}
	if !found {
		_, err := s.finish(readCtx, n, statusDropped, 0, "notification dropped: subject not found")
		return false, err
	}
	cancelRead()

	// Once the post starts, it and the write of its outcome run to the end
	// even if ctx ends (bounded), so a post Slack took is never left
	// pending to be posted again when the lease ends.
	postCtx, cancelPost := context.WithTimeout(context.WithoutCancel(ctx), postTimeout)
	status, perr := s.slack.Post(postCtx, string(url), text)
	cancelPost()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	switch {
	case perr == nil && status >= 200 && status <= 299:
		// Posted, but counted as sent only if this claim still held the row.
		return s.finish(ctx, n, statusSent, status, "notification sent")
	case perr == nil && Permanent(status):
		_, err := s.finish(ctx, n, statusFailed, status, "notification refused")
		return false, err
	case s.expired(n):
		_, err := s.finish(ctx, n, statusFailed, status, "notification given up", errAttr(perr)...)
		return false, err
	}
	return false, s.retry(ctx, n, status, perr)
}

// expired reports whether the alert was queued GiveUpAfter or more ago.
func (s *Sender) expired(n db.Notification) bool {
	return s.cfg.Now().Sub(n.CreatedAt) >= s.cfg.GiveUpAfter
}

// text builds the message from the database as it is now.
func (s *Sender) text(ctx context.Context, n db.Notification) (text string, found bool, err error) {
	switch Event(n.Event) {
	case EventRunLate, EventRunFailed:
		if n.RunID == nil {
			return "", false, nil
		}
		f, err := s.q.GetRunAlertFacts(ctx, db.GetRunAlertFactsParams{NamespaceID: n.NamespaceID, ID: *n.RunID})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("get run alert facts: %w", err)
		}
		late := timePtr(f.LateAt)
		return RunMessage{
			Event: Event(n.Event), Job: f.JobName, RunID: n.RunID.String(),
			DueAt: late, LateAt: late, FinishedAt: timePtr(f.FinishedAt), WaitedEvent: f.WaitedEvent,
			Now: s.cfg.Now(),
		}.Text(s.cfg.UIURL), true, nil
	case EventCoverageEnding:
		if n.CalendarID == nil {
			return "", false, nil
		}
		cal, err := s.q.GetCalendarByID(ctx, db.GetCalendarByIDParams{NamespaceID: n.NamespaceID, ID: *n.CalendarID})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("get calendar: %w", err)
		}
		return CalendarMessage{Calendar: cal.Name, HolidaysThrough: dateOf(cal.HolidaysThrough)}.Text(), true, nil
	}
	return "", false, nil
}

// finish ends the alert with status, counts it and, when msg is set, logs
// msg. A zero code keeps the last code seen. It reports whether the row was
// still this claim's to end: if not, nothing is counted (see lostClaim).
func (s *Sender) finish(ctx context.Context, n db.Notification, status string, code int, msg string, extra ...any) (recorded bool, err error) {
	rows, err := s.q.FinishNotification(ctx, db.FinishNotificationParams{
		NamespaceID: n.NamespaceID, ID: n.ID, Attempts: n.Attempts, Status: status,
		Now: s.cfg.Now(), LastStatusCode: statusCode(code),
	})
	if err != nil {
		return false, fmt.Errorf("finish notification: %w", err)
	}
	if rows == 0 {
		s.lostClaim(ctx, n)
		return false, nil
	}
	s.cfg.Metrics.Count(ctx, n.Event, status)
	if msg != "" {
		level := slog.LevelInfo
		if status == statusFailed {
			level = slog.LevelWarn
		}
		s.logger.Log(ctx, level, msg, s.attrs(n, code, extra...)...)
	}
	return true, nil
}

// retry schedules the next attempt after a retryable failure.
func (s *Sender) retry(ctx context.Context, n db.Notification, code int, postErr error) error {
	rows, err := s.q.RetryNotification(ctx, db.RetryNotificationParams{
		NamespaceID: n.NamespaceID, ID: n.ID, Attempts: n.Attempts,
		NextAttemptAt: s.cfg.Now().Add(backoff(n.Attempts)), LastStatusCode: statusCode(code),
	})
	if err != nil {
		return fmt.Errorf("retry notification: %w", err)
	}
	if rows == 0 {
		s.lostClaim(ctx, n)
		return nil
	}
	s.cfg.Metrics.Count(ctx, n.Event, OutcomeRetry)
	s.logger.WarnContext(ctx, "notification will be retried", s.attrs(n, code, errAttr(postErr)...)...)
	return nil
}

// lostClaim logs an outcome write that matched no row: the alert was
// claimed again by another sender after this claim's lease ended, or
// dropped (its webhook deleted) meanwhile. A post may then have gone out
// twice, or after the delete; the outcome is not counted.
func (s *Sender) lostClaim(ctx context.Context, n db.Notification) {
	s.logger.WarnContext(ctx, "notification state changed while claimed",
		"notification_id", n.ID.String(), "event", n.Event)
}

// attrs are the log fields of an alert: IDs, the event and the HTTP
// status, never the URL or the text.
func (s *Sender) attrs(n db.Notification, code int, extra ...any) []any {
	out := []any{"notification_id", n.ID.String(), "namespace_id", n.NamespaceID.String(), "event", n.Event}
	if code != 0 {
		out = append(out, "status", code)
	}
	return append(out, extra...)
}

// errAttr is the log field of a post error, if any. Post's errors never
// contain the URL.
func errAttr(err error) []any {
	if err == nil {
		return nil
	}
	return []any{"error", err}
}

// backoff is the wait after the attempts-th failed post:
// min(30s * 2^(attempts-1), 30m).
func backoff(attempts int32) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := firstBackoff
	for i := int32(1); i < attempts && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

// CheckCoverageOnce queues a calendar_coverage_ending alert for each
// calendar a current schedule names whose holidays run out within the
// coverage window (or were never entered), in namespaces that selected the
// event. Each holiday list alerts once. It returns how many were queued.
func (s *Sender) CheckCoverageOnce(ctx context.Context) (queued int, err error) {
	now := s.cfg.Now()
	y, m, d := now.UTC().Date()
	today := calendar.Date{Year: y, Month: m, Day: d}
	nsIDs, err := s.q.ListNamespaceIDs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list namespaces: %w", err)
	}
	for _, nsID := range nsIDs {
		cals, err := s.q.ListCoverageCalendars(ctx, nsID)
		if err != nil {
			return queued, fmt.Errorf("list coverage calendars: %w", err)
		}
		for _, cal := range cals {
			through := dateOf(cal.HolidaysThrough)
			if schedules.CoverageWarning(cal.Name, through, today) == "" {
				continue
			}
			key := "none"
			if through != nil {
				key = through.String()
			}
			n, err := s.q.EnqueueCalendarNotification(ctx, db.EnqueueCalendarNotificationParams{
				NamespaceID: nsID, CalendarID: &cal.ID, Now: now,
				DedupeKey: fmt.Sprintf("%s:%s:%s", EventCoverageEnding, cal.ID, key),
			})
			if err != nil {
				return queued, fmt.Errorf("enqueue calendar notification: %w", err)
			}
			if n > 0 {
				queued++
				s.logger.InfoContext(ctx, "calendar coverage alert queued",
					"namespace_id", nsID.String(), "calendar_id", cal.ID.String())
			}
		}
	}
	return queued, nil
}

func timePtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func dateOf(d pgtype.Date) *calendar.Date {
	if !d.Valid {
		return nil
	}
	y, m, day := d.Time.Date()
	return &calendar.Date{Year: y, Month: m, Day: day}
}

func statusCode(code int) pgtype.Int4 {
	if code == 0 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(code), Valid: true} //nolint:gosec // an HTTP status
}
