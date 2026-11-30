-- name: UpsertNotificationSettings :one
INSERT INTO notification_settings (namespace_id, slack_url_sealed, slack_host, events, jobs)
VALUES (@namespace_id, @slack_url_sealed, @slack_host, @events, @jobs)
ON CONFLICT (namespace_id) DO UPDATE
SET slack_url_sealed = EXCLUDED.slack_url_sealed, slack_host = EXCLUDED.slack_host,
    events = EXCLUDED.events, jobs = EXCLUDED.jobs, updated_at = now()
RETURNING *;

-- name: GetNotificationSettings :one
SELECT * FROM notification_settings
WHERE namespace_id = @namespace_id;

-- name: DeleteNotificationSettings :execrows
DELETE FROM notification_settings
WHERE namespace_id = @namespace_id;

-- name: DropPendingNotifications :execrows
-- Alerts still waiting to be sent are never sent once the settings are gone.
UPDATE notifications SET status = 'dropped', finished_at = now()
WHERE namespace_id = @namespace_id AND status = 'pending';

-- name: ListNotificationNamespaces :many
-- Namespaces with alerts due by @now. The sender then claims one namespace
-- at a time.
SELECT DISTINCT namespace_id FROM notifications
WHERE status = 'pending' AND next_attempt_at <= @now::timestamptz
ORDER BY namespace_id;

-- name: ClaimDueNotifications :many
-- Leases due alerts until @lease_until and counts the attempt. SKIP LOCKED
-- plus the lease keeps API replicas from sending the same alert.
UPDATE notifications SET next_attempt_at = @lease_until::timestamptz, attempts = attempts + 1
WHERE id IN (
    SELECT c.id FROM notifications c
    WHERE c.namespace_id = @namespace_id AND c.status = 'pending' AND c.next_attempt_at <= @now::timestamptz
    ORDER BY c.next_attempt_at
    LIMIT @row_limit
    FOR UPDATE SKIP LOCKED
)
AND namespace_id = @namespace_id
RETURNING *;

-- name: FinishNotification :execrows
-- Ends a claimed alert. A NULL status code keeps the last one seen. The
-- attempts check leaves alone a row another sender claimed again since, or
-- one already dropped.
UPDATE notifications SET status = @status::text, finished_at = @now::timestamptz,
    last_status_code = COALESCE(sqlc.narg(last_status_code)::int, last_status_code)
WHERE namespace_id = @namespace_id AND id = @id AND status = 'pending' AND attempts = @attempts;

-- name: RetryNotification :execrows
-- Schedules a claimed alert's next attempt, under the same check as
-- FinishNotification.
UPDATE notifications SET next_attempt_at = @next_attempt_at::timestamptz,
    last_status_code = COALESCE(sqlc.narg(last_status_code)::int, last_status_code)
WHERE namespace_id = @namespace_id AND id = @id AND status = 'pending' AND attempts = @attempts;

-- name: GetRunAlertFacts :one
-- What a run alert says, read at send time: never inputs, outputs or error
-- text. waited_event is the event of a timed out event wait whose task
-- attempt failed with EventNotReceived, or ''.
SELECT j.name AS job_name, r.status, r.late_at, r.finished_at,
    COALESCE((
        SELECT w.name FROM event_waits w
        JOIN task_runs t ON t.namespace_id = w.namespace_id AND t.run_id = w.run_id AND t.task_id = w.task_id
        WHERE w.namespace_id = r.namespace_id AND w.run_id = r.id
          AND w.status = 'timed_out' AND t.error_type = 'EventNotReceived'
        ORDER BY w.ended_at DESC NULLS LAST, w.task_id
        LIMIT 1
    ), '')::text AS waited_event
FROM runs r
JOIN jobs j ON j.namespace_id = r.namespace_id AND j.id = r.job_id
WHERE r.namespace_id = @namespace_id AND r.id = @id;

-- name: ListCoverageCalendars :many
-- Calendars a current schedule names, in a namespace whose settings select
-- calendar_coverage_ending.
SELECT c.* FROM calendars c
WHERE c.namespace_id = @namespace_id
  AND EXISTS (
      SELECT 1 FROM job_schedules s
      WHERE s.namespace_id = c.namespace_id AND s.calendar_id = c.id AND NOT s.deleted
  )
  AND EXISTS (
      SELECT 1 FROM notification_settings n
      WHERE n.namespace_id = c.namespace_id AND 'calendar_coverage_ending' = ANY(n.events)
  )
ORDER BY c.name;

-- name: EnqueueCalendarNotification :execrows
-- Queues a calendar_coverage_ending alert; the dedupe key holds the
-- holidays_through date, so each holiday list alerts once.
INSERT INTO notifications (namespace_id, event, dedupe_key, calendar_id, next_attempt_at, created_at)
VALUES (@namespace_id, 'calendar_coverage_ending', @dedupe_key, @calendar_id, @now::timestamptz, @now::timestamptz)
ON CONFLICT (namespace_id, dedupe_key) DO NOTHING;
