-- +goose Up
-- API tokens. Only the SHA-256 of the token is stored; the plaintext is
-- shown once when the token is created.
CREATE TABLE api_tokens (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id uuid        NOT NULL REFERENCES namespaces (id) ON DELETE RESTRICT,
    name         text        NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    token_hash   bytea       NOT NULL UNIQUE CHECK (length(token_hash) = 32),
    scopes       text[]      NOT NULL CHECK (
        cardinality(scopes) > 0
        AND scopes <@ ARRAY['read', 'run', 'approve', 'admin']::text[]
    ),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz,
    UNIQUE (namespace_id, id)
);

CREATE INDEX api_tokens_namespace_idx ON api_tokens (namespace_id, created_at DESC, id);

-- +goose Down
DROP TABLE api_tokens;
