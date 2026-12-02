-- name: CreateToken :one
INSERT INTO api_tokens (namespace_id, name, token_hash, scopes)
VALUES (@namespace_id, @name, @token_hash, @scopes)
RETURNING *;

-- name: GetTokenByHash :one
-- Authentication lookup. This is the one query not filtered by namespace:
-- it is how the caller's namespace is found.
SELECT t.id, t.name, t.namespace_id, n.name AS namespace_name, t.scopes, t.revoked_at, t.last_used_at
FROM api_tokens t
JOIN namespaces n ON n.id = t.namespace_id
WHERE t.token_hash = @token_hash;

-- name: TouchToken :exec
-- Records use at most once a minute per token.
UPDATE api_tokens SET last_used_at = now()
WHERE namespace_id = @namespace_id AND id = @id
  AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: ListTokens :many
SELECT * FROM api_tokens
WHERE namespace_id = @namespace_id
  AND (NOT @has_cursor::boolean OR (created_at, id) < (@cursor_created_at::timestamptz, @cursor_id::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: GetToken :one
SELECT * FROM api_tokens
WHERE namespace_id = @namespace_id AND id = @id;

-- name: RevokeToken :one
UPDATE api_tokens SET revoked_at = COALESCE(revoked_at, now())
WHERE namespace_id = @namespace_id AND id = @id
RETURNING *;
