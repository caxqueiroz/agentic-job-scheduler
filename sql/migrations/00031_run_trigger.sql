-- +goose Up
-- What started a run. Manual, API and agent are declared by the caller of
-- StartRun; schedule and webhook are set by the server only.
ALTER TABLE runs ADD COLUMN triggered_by text NOT NULL DEFAULT 'api'
    CHECK (triggered_by IN ('manual', 'schedule', 'webhook', 'agent', 'api'));

-- A scheduled run is created by its own workflow, so it is already started:
-- it is never pending and the reconciler never starts it again.
ALTER TABLE runs ADD CONSTRAINT runs_scheduled_started
    CHECK (triggered_by <> 'schedule' OR (temporal_run_id IS NOT NULL AND status <> 'pending'));

CREATE INDEX runs_namespace_trigger_created_idx ON runs (namespace_id, triggered_by, created_at DESC, id DESC);

-- +goose Down
DROP INDEX runs_namespace_trigger_created_idx;
ALTER TABLE runs DROP CONSTRAINT runs_scheduled_started;
ALTER TABLE runs DROP COLUMN triggered_by;
