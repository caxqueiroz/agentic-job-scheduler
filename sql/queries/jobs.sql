-- name: EnsureJob :exec
INSERT INTO jobs (namespace_id, name) VALUES (@namespace_id, @name)
ON CONFLICT (namespace_id, name) DO NOTHING;

-- name: LockJob :one
-- Serialises concurrent deploys of one job inside a transaction.
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND name = @name FOR UPDATE;

-- name: SetJobLatestVersion :exec
UPDATE jobs SET latest_version = @latest_version, updated_at = now()
WHERE namespace_id = @namespace_id AND id = @id;

-- name: GetJobByName :one
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND name = @name;

-- name: GetJobByID :one
SELECT * FROM jobs WHERE namespace_id = @namespace_id AND id = @id;

-- name: ListJobs :many
SELECT * FROM jobs
WHERE namespace_id = @namespace_id AND name > @after_name::text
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
