-- +goose Up
-- The searchable index of runs. Temporal holds the execution state; this
-- table is updated by the API (start, cancel request) and the orchestrator
-- (progress and terminal status).
CREATE TABLE runs (
    id                    uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id          uuid        NOT NULL,
    job_id                uuid        NOT NULL,
    job_version_id        uuid        NOT NULL,
    status                text        NOT NULL DEFAULT 'pending' CHECK (status IN (
        'pending', 'running', 'cancelling', 'succeeded', 'failed', 'cancelled'
    )),
    inputs                jsonb       NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(inputs) = 'object'),
    workflow_id           text        NOT NULL UNIQUE,
    temporal_run_id       text,
    start_attempts        integer     NOT NULL DEFAULT 0,
    last_start_attempt_at timestamptz,
    cancel_requested_at   timestamptz,
    -- Lease for the reconciler: a run is not checked again before this time
    -- plus the reconcile interval, so API replicas do not collide.
    last_checked_at       timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    started_at            timestamptz,
    finished_at           timestamptz,
    error                 text,
    -- The run's version must belong to the run's job in the run's namespace.
    FOREIGN KEY (namespace_id, job_id, job_version_id)
        REFERENCES job_versions (namespace_id, job_id, id) ON DELETE RESTRICT,
    UNIQUE (namespace_id, id)
);

CREATE INDEX runs_namespace_created_idx ON runs (namespace_id, created_at DESC, id DESC);
CREATE INDEX runs_namespace_job_created_idx ON runs (namespace_id, job_id, created_at DESC, id DESC);
CREATE INDEX runs_namespace_status_created_idx ON runs (namespace_id, status, created_at DESC, id DESC);
CREATE INDEX runs_reconcile_idx ON runs (namespace_id, (COALESCE(last_checked_at, created_at)))
    WHERE status IN ('pending', 'cancelling');

-- +goose Down
DROP TABLE runs;
