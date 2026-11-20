-- +goose Up
-- Per-job webhooks. The id is part of the public URL together with the
-- namespace name; only the SHA-256 of the secret is stored. A job has at most
-- one webhook that is not revoked.
CREATE TABLE job_webhooks (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id uuid        NOT NULL,
    job_id       uuid        NOT NULL,
    secret_hash  bytea       NOT NULL UNIQUE CHECK (length(secret_hash) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz,
    FOREIGN KEY (namespace_id, job_id) REFERENCES jobs (namespace_id, id) ON DELETE RESTRICT,
    UNIQUE (namespace_id, id)
);

CREATE UNIQUE INDEX job_webhooks_one_active_idx ON job_webhooks (namespace_id, job_id)
    WHERE revoked_at IS NULL;

-- +goose Down
DROP TABLE job_webhooks;
