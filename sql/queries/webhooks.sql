-- name: RevokeJobWebhooks :execrows
UPDATE job_webhooks SET revoked_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL
  AND event_name IS NOT DISTINCT FROM sqlc.narg(event_name)::text;

-- name: RevokeAllJobWebhooks :execrows
-- Deleting a job: its run webhook and every event webhook.
UPDATE job_webhooks SET revoked_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL;

-- name: InsertJobWebhook :one
INSERT INTO job_webhooks (namespace_id, job_id, secret_hash, event_name)
VALUES (@namespace_id, @job_id, @secret_hash, sqlc.narg(event_name)::text)
RETURNING *;

-- name: GetActiveJobWebhook :one
SELECT * FROM job_webhooks
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL
  AND event_name IS NOT DISTINCT FROM sqlc.narg(event_name)::text;

-- name: GetWebhookForDelivery :one
-- Looks a webhook up by the namespace name and id from its URL. A webhook of
-- another namespace, or of a deleted job, is never found.
SELECT w.id, w.namespace_id, w.job_id, w.secret_hash, w.event_name, j.name AS job_name
FROM job_webhooks w
JOIN namespaces n ON n.id = w.namespace_id
JOIN jobs j ON j.namespace_id = w.namespace_id AND j.id = w.job_id
WHERE n.name = @namespace_name AND w.id = @id AND w.revoked_at IS NULL AND j.deleted_at IS NULL;

-- name: TouchJobWebhook :exec
UPDATE job_webhooks SET last_used_at = now()
WHERE namespace_id = @namespace_id AND id = @id;

-- name: ListActiveJobWebhooks :many
-- A job's active webhooks: the run webhook first, then event webhooks by event name.
SELECT * FROM job_webhooks
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL
ORDER BY (event_name IS NOT NULL), event_name, id;

-- name: ListActiveNamespaceWebhooks :many
-- Every job's active webhooks in a namespace: by job name, then the run
-- webhook first, then event webhooks by event name.
SELECT w.*, j.name AS job_name
FROM job_webhooks w
JOIN jobs j ON j.namespace_id = w.namespace_id AND j.id = w.job_id
WHERE w.namespace_id = @namespace_id AND w.revoked_at IS NULL
ORDER BY j.name, (w.event_name IS NOT NULL), w.event_name, w.id;
