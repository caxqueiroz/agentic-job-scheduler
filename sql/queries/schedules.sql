-- name: PutScheduleWanted :one
-- Deploy of a version with a schedule: the new wanted state; a tombstone
-- comes back to life. With @paused the schedule is paused with @pause_note,
-- also when it is created; without, the pause state is kept.
INSERT INTO job_schedules (namespace_id, job_id, job_version_id, temporal_schedule_id, cron, timezone, overlap,
                           paused, pause_note)
VALUES (@namespace_id, @job_id, @job_version_id, @temporal_schedule_id, @cron, @timezone, @overlap,
        @paused::boolean, @pause_note::text)
ON CONFLICT (namespace_id, job_id) DO UPDATE SET
    job_version_id = EXCLUDED.job_version_id,
    cron = EXCLUDED.cron,
    timezone = EXCLUDED.timezone,
    overlap = EXCLUDED.overlap,
    paused = job_schedules.paused OR EXCLUDED.paused,
    pause_note = CASE WHEN EXCLUDED.paused THEN EXCLUDED.pause_note ELSE job_schedules.pause_note END,
    deleted = false,
    generation = job_schedules.generation + 1,
    updated_at = now()
RETURNING *;

-- name: TombstoneSchedule :execrows
-- Deploy of a version without a schedule.
UPDATE job_schedules SET deleted = true, generation = generation + 1, updated_at = now(),
    tombstone_checked_at = NULL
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
UPDATE job_schedules SET synced_generation = @generation, sync_error = NULL, sync_failed_at = NULL, synced_at = now()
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
