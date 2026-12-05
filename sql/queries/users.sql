-- name: GetUserByIdentity :one
SELECT u.*
FROM user_identities i
JOIN users u ON u.id = i.user_id
WHERE i.provider = @provider AND i.subject = @subject;

-- name: CreateUser :one
INSERT INTO users (email, display_name)
VALUES (@email, @display_name)
RETURNING *;

-- name: CreateUserIdentity :exec
INSERT INTO user_identities (user_id, provider, subject, email)
VALUES (@user_id, @provider, @subject, @email);

-- name: UpdateUserProfile :one
UPDATE users
SET email = @email, display_name = @display_name, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: UpdateUserIdentityEmail :exec
UPDATE user_identities
SET email = @email
WHERE provider = @provider AND subject = @subject;

-- name: MarkUserProvisioned :exec
UPDATE users
SET provisioned_at = COALESCE(provisioned_at, now()), updated_at = now()
WHERE id = @id;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = @id;

-- name: GetUsersByIDs :many
SELECT * FROM users
WHERE id = ANY(@ids::uuid[])
ORDER BY lower(email), id;

-- name: ListUsersByQuery :many
SELECT * FROM users
WHERE disabled_at IS NULL
  AND (@query::text = '' OR lower(email) LIKE '%' || lower(@query::text) || '%'
       OR lower(display_name) LIKE '%' || lower(@query::text) || '%')
ORDER BY lower(email), id
LIMIT @row_limit;

-- name: DisableUser :one
UPDATE users
SET disabled_at = COALESCE(disabled_at, now()), updated_at = now()
WHERE id = @id
RETURNING *;
