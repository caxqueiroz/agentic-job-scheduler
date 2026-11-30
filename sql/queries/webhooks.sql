-- name: RevokeJobWebhooks :execrows
UPDATE job_webhooks SET revoked_at = now()
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL;

-- name: InsertJobWebhook :one
INSERT INTO job_webhooks (namespace_id, job_id, secret_hash)
VALUES (@namespace_id, @job_id, @secret_hash)
RETURNING *;

-- name: GetActiveJobWebhook :one
SELECT * FROM job_webhooks
WHERE namespace_id = @namespace_id AND job_id = @job_id AND revoked_at IS NULL;

-- name: GetWebhookForDelivery :one
-- Looks a webhook up by the namespace name and id from its URL. A webhook of
-- another namespace, or of a deleted job, is never found.
SELECT w.id, w.namespace_id, w.job_id, w.secret_hash, j.name AS job_name
FROM job_webhooks w
JOIN namespaces n ON n.id = w.namespace_id
JOIN jobs j ON j.namespace_id = w.namespace_id AND j.id = w.job_id
WHERE n.name = @namespace_name AND w.id = @id AND w.revoked_at IS NULL AND j.deleted_at IS NULL;

-- name: TouchJobWebhook :exec
UPDATE job_webhooks SET last_used_at = now()
WHERE namespace_id = @namespace_id AND id = @id;
