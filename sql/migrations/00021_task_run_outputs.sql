-- +goose Up
-- The outputs of a succeeded task attempt (a JSON object).
ALTER TABLE task_runs ADD COLUMN outputs jsonb;

-- +goose Down
ALTER TABLE task_runs DROP COLUMN outputs;
