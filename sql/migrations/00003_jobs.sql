-- +goose Up
-- A job is a name in a namespace. Its code and spec live in job_versions.
CREATE TABLE jobs (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id   uuid        NOT NULL REFERENCES namespaces (id) ON DELETE RESTRICT,
    name           text        NOT NULL CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'),
    latest_version integer     NOT NULL DEFAULT 0 CHECK (latest_version >= 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (namespace_id, name),
    UNIQUE (namespace_id, id)
);

-- +goose Down
DROP TABLE jobs;
