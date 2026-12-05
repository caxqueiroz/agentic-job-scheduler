-- name: EnsureNamespace :one
-- Creates the namespace if it does not exist and returns it.
INSERT INTO namespaces (name) VALUES (@name)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING *;

-- name: GetNamespace :one
SELECT * FROM namespaces WHERE id = @id;

-- name: GetNamespaceByName :one
SELECT * FROM namespaces WHERE name = @name;

-- name: ListNamespacesByIDs :many
SELECT * FROM namespaces
WHERE id = ANY(@ids::uuid[])
ORDER BY name;

-- name: ListNamespaceIDs :many
-- Used by the reconciler, which then works one namespace at a time.
SELECT id FROM namespaces ORDER BY id;
