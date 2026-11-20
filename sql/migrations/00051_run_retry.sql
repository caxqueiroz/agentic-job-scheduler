-- +goose Up
-- Runs started by RetryRun. retry_of_run_id is the run retried; with
-- retry_from_task_id, reuse holds the outputs of the upstream tasks to
-- reuse, frozen when the retry was created from the retried run's Temporal
-- state (never from the index). The workflow reads reuse once, through
-- LoadRun, so it is recorded in the new run's history.
ALTER TABLE runs
    ADD COLUMN retry_of_run_id    uuid,
    ADD COLUMN retry_from_task_id text CHECK (length(retry_from_task_id) BETWEEN 1 AND 200),
    ADD COLUMN reuse              jsonb,
    ADD CONSTRAINT runs_retry_of_fk FOREIGN KEY (namespace_id, retry_of_run_id)
        REFERENCES runs (namespace_id, id) ON DELETE SET NULL (retry_of_run_id),
    ADD CONSTRAINT runs_retry_from_needs_retry_of CHECK (retry_from_task_id IS NULL OR retry_of_run_id IS NOT NULL);

-- A task attempt that did not run: its outputs were reused from this run.
ALTER TABLE task_runs ADD COLUMN reused_from_run_id uuid;

-- +goose Down
ALTER TABLE task_runs DROP COLUMN reused_from_run_id;
ALTER TABLE runs
    DROP CONSTRAINT runs_retry_from_needs_retry_of,
    DROP CONSTRAINT runs_retry_of_fk,
    DROP COLUMN reuse,
    DROP COLUMN retry_from_task_id,
    DROP COLUMN retry_of_run_id;
