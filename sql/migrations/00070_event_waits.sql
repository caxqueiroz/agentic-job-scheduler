-- +goose Up
-- Events a job receives from outside, and the event wait steps of runs that
-- look for them. The workflow owns the outcome of a wait; the table is an
-- index the API reads to find the runs to signal and to show progress.
CREATE TABLE job_events (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id     uuid        NOT NULL,
    job_id           uuid        NOT NULL,
    name             text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9_]{0,62}$'),
    received_at      timestamptz NOT NULL DEFAULT now(),
    -- Any JSON value, including a string or null.
    body             jsonb       NOT NULL,
    source           text        NOT NULL CHECK (source IN ('webhook', 'api')),
    -- The API token that sent the event. Never the token itself.
    sent_by_token_id uuid,
    FOREIGN KEY (namespace_id, job_id) REFERENCES jobs (namespace_id, id) ON DELETE CASCADE
);

CREATE INDEX job_events_lookup_idx ON job_events (namespace_id, job_id, name, received_at DESC);

CREATE TABLE event_waits (
    namespace_id uuid        NOT NULL,
    run_id       uuid        NOT NULL,
    task_id      text        NOT NULL CHECK (length(task_id) BETWEEN 1 AND 200),
    job_id       uuid        NOT NULL,
    name         text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9_]{0,62}$'),
    -- Events received at or after this time count for the wait.
    since        timestamptz NOT NULL,
    started_at   timestamptz NOT NULL,
    deadline     timestamptz NOT NULL,
    status       text        NOT NULL CHECK (status IN ('waiting', 'received', 'timed_out', 'cancelled')),
    event_id     uuid        REFERENCES job_events (id) ON DELETE SET NULL,
    ended_at     timestamptz,
    PRIMARY KEY (run_id, task_id),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE
);

CREATE INDEX event_waits_open_idx ON event_waits (namespace_id, job_id, name) WHERE status = 'waiting';

-- Event webhooks reuse job_webhooks: a NULL event_name is the run webhook.
-- A job has at most one active webhook per event name, and one active run
-- webhook.
ALTER TABLE job_webhooks
    ADD COLUMN event_name text CHECK (event_name ~ '^[a-z][a-z0-9_]{0,62}$');

DROP INDEX job_webhooks_one_active_idx;
CREATE UNIQUE INDEX job_webhooks_one_active_idx ON job_webhooks (namespace_id, job_id, coalesce(event_name, ''))
    WHERE revoked_at IS NULL;

-- +goose Down
DROP INDEX job_webhooks_one_active_idx;
-- Event webhooks cannot exist in the old schema.
DELETE FROM job_webhooks WHERE event_name IS NOT NULL;
ALTER TABLE job_webhooks DROP COLUMN event_name;
CREATE UNIQUE INDEX job_webhooks_one_active_idx ON job_webhooks (namespace_id, job_id)
    WHERE revoked_at IS NULL;
DROP TABLE event_waits;
DROP TABLE job_events;
