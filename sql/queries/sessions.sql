-- name: CreateUserSession :one
INSERT INTO user_sessions (user_id, namespace_id, session_hash, expires_at)
VALUES (@user_id, sqlc.narg(namespace_id)::uuid, @session_hash, @expires_at)
RETURNING *;

-- name: GetUserSessionByHash :one
SELECT s.id, s.user_id, s.namespace_id, s.created_at, s.last_used_at, s.expires_at, s.revoked_at,
       u.email, u.display_name, u.disabled_at,
       COALESCE(n.name, '')::text AS namespace_name
FROM user_sessions s
JOIN users u ON u.id = s.user_id
LEFT JOIN namespaces n ON n.id = s.namespace_id
WHERE s.session_hash = @session_hash;

-- name: TouchUserSession :exec
UPDATE user_sessions
SET last_used_at = now(), expires_at = GREATEST(expires_at, @new_expires_at::timestamptz)
WHERE id = @id
  AND revoked_at IS NULL
  AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: UpdateUserSessionNamespace :execrows
UPDATE user_sessions
SET namespace_id = @namespace_id
WHERE id = @id AND user_id = @user_id AND revoked_at IS NULL;

-- name: RevokeUserSessionByHash :exec
UPDATE user_sessions
SET revoked_at = COALESCE(revoked_at, now())
WHERE session_hash = @session_hash;

-- name: RevokeAllUserSessions :exec
UPDATE user_sessions
SET revoked_at = COALESCE(revoked_at, now())
WHERE user_id = @user_id AND revoked_at IS NULL;

-- name: DeleteExpiredUserSessions :exec
DELETE FROM user_sessions
WHERE (revoked_at IS NOT NULL AND revoked_at < now() - interval '30 days')
   OR expires_at < now() - interval '30 days';
