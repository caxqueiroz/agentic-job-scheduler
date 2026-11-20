-- +goose Up
-- The resolved inputs (arguments) of a task attempt, a JSON object. The
-- orchestrator redacts secret-looking keys and values before writing, so
-- secrets never reach the index. NULL for attempts recorded before this.
ALTER TABLE task_runs ADD COLUMN inputs jsonb;

-- +goose Down
ALTER TABLE task_runs DROP COLUMN inputs;
