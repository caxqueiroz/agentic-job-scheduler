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
