-- +goose Up
-- The wanted state of each job's Temporal Schedule. Deploys, pause and
-- resume change a row and bump generation; the API applies the row to
-- Temporal while holding the row lock and then sets synced_generation, so
-- the last write to Temporal is always the newest row. A deploy without a
-- schedule keeps the row as a tombstone (deleted) so there is always a row
-- to lock.
CREATE TABLE job_schedules (
    namespace_id         uuid        NOT NULL,
    job_id               uuid        NOT NULL,
    job_version_id       uuid        NOT NULL,
    temporal_schedule_id text        NOT NULL UNIQUE CHECK (length(temporal_schedule_id) BETWEEN 1 AND 200),
    cron                 text        NOT NULL CHECK (length(cron) BETWEEN 1 AND 200),
    timezone             text        NOT NULL CHECK (length(timezone) BETWEEN 1 AND 100),
    overlap              text        NOT NULL CHECK (overlap IN ('skip', 'buffer_one', 'allow_all')),
    paused               boolean     NOT NULL DEFAULT false,
    pause_note           text        NOT NULL DEFAULT '' CHECK (length(pause_note) <= 1000),
    deleted              boolean     NOT NULL DEFAULT false,
    generation           bigint      NOT NULL DEFAULT 1 CHECK (generation > 0),
    synced_generation    bigint      NOT NULL DEFAULT 0 CHECK (synced_generation >= 0),
    sync_error           text,
    -- Last failed sync. The reconciler retries the least recently failed
    -- first, so failing schedules never hold back the others.
    sync_failed_at       timestamptz,
    synced_at            timestamptz,
    -- Last time the reconciler checked that Temporal has no schedule for this
    -- tombstone. Checks go to the least recently checked first, so every
    -- tombstone is checked in turn however many there are.
    tombstone_checked_at timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace_id, job_id),
    FOREIGN KEY (namespace_id, job_id) REFERENCES jobs (namespace_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (namespace_id, job_id, job_version_id)
        REFERENCES job_versions (namespace_id, job_id, id) ON DELETE RESTRICT
);

CREATE INDEX job_schedules_unsynced_idx ON job_schedules (namespace_id, sync_failed_at NULLS FIRST, updated_at)
    WHERE generation > synced_generation;
CREATE INDEX job_schedules_tombstones_idx ON job_schedules (namespace_id, tombstone_checked_at NULLS FIRST, updated_at)
    WHERE deleted;

-- +goose Down
DROP TABLE job_schedules;
