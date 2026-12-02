-- name: EnsureJob :exec
-- Creates the live job of that name unless there is one. Deleted jobs do
-- not count: their names are free.
INSERT INTO jobs (namespace_id, name) VALUES (@namespace_id, @name)
ON CONFLICT (namespace_id, name) WHERE deleted_at IS NULL DO NOTHING;

-- name: DeletedJobsLatestVersion :one
-- The highest version deployed under this name by jobs since deleted. A
-- new job of the name numbers its versions after it, so a name and a
-- version always mean one spec (clients look versions up by job name).
SELECT COALESCE(max(latest_version), 0)::integer AS latest_version FROM jobs
WHERE namespace_id = @namespace_id AND name = @name AND deleted_at IS NOT NULL;

-- name: LockJob :one
-- Serialises concurrent deploys and deletes of one live job inside a
-- transaction. A job deleted while this waited is not returned.
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND name = @name AND deleted_at IS NULL FOR UPDATE;

-- name: SetJobLatestVersion :exec
UPDATE jobs SET latest_version = @latest_version, updated_at = now()
WHERE namespace_id = @namespace_id AND id = @id;

-- name: MarkJobDeleted :execrows
UPDATE jobs SET deleted_at = now(), updated_at = now()
WHERE namespace_id = @namespace_id AND id = @id AND deleted_at IS NULL;

-- name: GetJobByName :one
-- The live job of that name.
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND name = @name AND deleted_at IS NULL;

-- name: GetJobByID :one
-- A live job.
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND id = @id AND deleted_at IS NULL;

-- name: ListJobs :many
SELECT * FROM jobs
WHERE namespace_id = @namespace_id AND name > @after_name::text AND deleted_at IS NULL
ORDER BY name
LIMIT @row_limit;

-- name: InsertJobVersion :one
INSERT INTO job_versions (namespace_id, job_id, version, spec, code_ref, spec_digest)
VALUES (@namespace_id, @job_id, @version, @spec, @code_ref, @spec_digest)
RETURNING *;

-- name: GetJobVersion :one
SELECT * FROM job_versions
WHERE namespace_id = @namespace_id AND job_id = @job_id AND version = @version;

-- name: GetJobVersionByID :one
SELECT * FROM job_versions WHERE namespace_id = @namespace_id AND id = @id;

-- name: ListJobVersions :many
SELECT * FROM job_versions
WHERE namespace_id = @namespace_id AND job_id = @job_id AND version < @before_version::integer
ORDER BY version DESC
LIMIT @row_limit;

-- name: ListJobsWithLiveRuns :many
-- Names of the jobs that have a pending, running or cancelling run.
SELECT j.id, j.name
FROM jobs j
WHERE j.namespace_id = @namespace_id
  AND j.id IN (
    SELECT r.job_id FROM runs r
    WHERE r.namespace_id = @namespace_id AND r.status IN ('pending', 'running', 'cancelling')
  )
ORDER BY j.name;
