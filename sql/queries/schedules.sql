-- name: PutScheduleWanted :one
-- Deploy of a version with a schedule: the new wanted state; a tombstone
-- comes back to life. With @paused the schedule is paused with @pause_note,
-- also when it is created; without, the pause state is kept.
INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap,
    calendar_id, business_day_n, business_day_at, paused, pause_note)
VALUES (@namespace_id, @job_id, @job_version_id, @temporal_schedule_id, @cron, @timezone, @overlap,
    sqlc.narg(calendar_id)::uuid, sqlc.narg(business_day_n)::smallint, sqlc.narg(business_day_at)::text,
    @paused::boolean, @pause_note::text)
ON CONFLICT (namespace_id, job_id) DO UPDATE SET
    job_version_id = EXCLUDED.job_version_id,
    cron = EXCLUDED.cron,
    timezone = EXCLUDED.timezone,
    overlap = EXCLUDED.overlap,
    calendar_id = EXCLUDED.calendar_id,
    business_day_n = EXCLUDED.business_day_n,
    business_day_at = EXCLUDED.business_day_at,
    paused = job_schedules.paused OR EXCLUDED.paused,
    pause_note = CASE WHEN EXCLUDED.paused THEN EXCLUDED.pause_note ELSE job_schedules.pause_note END,
    deleted = false,
    generation = job_schedules.generation + 1,
    updated_at = now()
RETURNING *;

-- name: TombstoneSchedule :execrows
-- Deploy of a version without a schedule. The tombstone names no calendar,
-- so it never keeps one from being deleted.
UPDATE job_schedules SET deleted = true, generation = generation + 1, updated_at = now(),
    tombstone_checked_at = NULL, calendar_id = NULL
WHERE namespace_id = @namespace_id AND job_id = @job_id AND NOT deleted;

-- name: SetSchedulePaused :one
UPDATE job_schedules SET
    paused = @paused, pause_note = @pause_note, generation = generation + 1, updated_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id AND NOT deleted
RETURNING *;

-- name: GetSchedule :one
SELECT * FROM job_schedules WHERE namespace_id = @namespace_id AND job_id = @job_id;

-- name: LockSchedule :one
-- Held while the row is applied to Temporal: syncs of one job never overlap
-- and writers wait, so the row cannot change while it is applied.
SELECT * FROM job_schedules WHERE namespace_id = @namespace_id AND job_id = @job_id FOR UPDATE;

-- name: TryLockSchedule :one
-- The reconciler's lock: a job another replica is syncing is skipped.
SELECT * FROM job_schedules WHERE namespace_id = @namespace_id AND job_id = @job_id
FOR UPDATE SKIP LOCKED;

-- name: AckScheduleSync :execrows
-- Marks a generation applied, only if the row still has that generation.
-- horizon_until is the end of the computed run times applied (NULL without
-- a calendar).
UPDATE job_schedules SET synced_generation = @generation, sync_error = NULL, sync_failed_at = NULL, synced_at = now(),
    horizon_until = sqlc.narg(horizon_until)::timestamptz
WHERE namespace_id = @namespace_id AND job_id = @job_id AND generation = @generation;

-- name: RecordScheduleSyncError :exec
UPDATE job_schedules SET sync_error = @sync_error::text, sync_failed_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id;

-- name: ListUnsyncedSchedules :many
-- Never tried or least recently failed first, so every unsynced schedule
-- gets its turn however many keep failing.
SELECT job_id FROM job_schedules
WHERE namespace_id = @namespace_id AND generation > synced_generation
ORDER BY sync_failed_at NULLS FIRST, updated_at, job_id
LIMIT @row_limit;

-- name: ListRecentScheduleTombstones :many
-- Synced tombstones deleted since @since, least recently checked first. The
-- reconciler checks that Temporal has no schedule for them, in case a create
-- whose outcome was unknown landed after the delete, and marks each one
-- checked, so the next pass moves on to the others.
SELECT job_id FROM job_schedules
WHERE namespace_id = @namespace_id AND deleted AND generation = synced_generation
  AND updated_at >= @since::timestamptz
ORDER BY tombstone_checked_at NULLS FIRST, updated_at, job_id
LIMIT @row_limit;

-- name: MarkScheduleTombstoneChecked :exec
-- Leaves updated_at alone: the check window counts from the delete.
UPDATE job_schedules SET tombstone_checked_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id AND deleted;

-- name: BumpCalendarSchedules :many
-- A calendar's weekend days or holidays changed: every current schedule
-- naming it must be applied again.
UPDATE job_schedules SET generation = generation + 1, updated_at = now()
WHERE namespace_id = @namespace_id AND calendar_id = @calendar_id AND NOT deleted
RETURNING job_id;

-- name: ListJobNamesUsingCalendar :many
-- Jobs whose current schedule names the calendar, by name; one more than
-- the 10 an error message lists, to tell whether there are more.
SELECT j.name FROM job_schedules s
JOIN jobs j ON j.namespace_id = s.namespace_id AND j.id = s.job_id
WHERE s.namespace_id = @namespace_id AND s.calendar_id = @calendar_id AND NOT s.deleted
ORDER BY j.name
LIMIT 11;

-- name: CountJobsUsingCalendar :one
SELECT count(*) FROM job_schedules
WHERE namespace_id = @namespace_id AND calendar_id = @calendar_id AND NOT deleted;

-- name: BumpExpiringHorizons :many
-- Synced calendar schedules whose computed run times end before @before
-- are applied again, so the horizon rolls forward without a deploy.
UPDATE job_schedules SET generation = generation + 1, updated_at = now()
WHERE namespace_id = @namespace_id AND calendar_id IS NOT NULL AND NOT deleted
  AND generation = synced_generation AND horizon_until < @before::timestamptz
RETURNING job_id;

-- name: ListBusinessDaySchedulesOnCalendar :many
-- Current business-day schedules naming the calendar, for checking that a
-- weekend change leaves their Nth business day reachable.
SELECT j.name, s.business_day_n FROM job_schedules s
JOIN jobs j ON j.namespace_id = s.namespace_id AND j.id = s.job_id
WHERE s.namespace_id = @namespace_id AND s.calendar_id = @calendar_id AND NOT s.deleted
  AND s.business_day_n IS NOT NULL
ORDER BY abs(s.business_day_n) DESC, j.name;

-- name: ListNamespaceSchedules :many
-- Every live (not deleted) schedule of the namespace, paused ones included,
-- with its job's name and the scheduled version number.
SELECT sqlc.embed(s), j.name AS job_name, v.version AS job_version
FROM job_schedules s
JOIN jobs j ON j.namespace_id = s.namespace_id AND j.id = s.job_id
JOIN job_versions v ON v.namespace_id = s.namespace_id AND v.id = s.job_version_id
WHERE s.namespace_id = @namespace_id AND NOT s.deleted
ORDER BY j.name;
