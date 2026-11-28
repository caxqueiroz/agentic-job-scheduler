-- +goose Up
-- The time a run went past its job's late_after. It is the due time, not the
-- moment the flag was written. Null means the run is not late.
ALTER TABLE runs ADD COLUMN late_at timestamptz;

CREATE INDEX runs_namespace_late_created_idx ON runs (namespace_id, created_at DESC, id DESC) WHERE late_at IS NOT NULL;

-- +goose Down
DROP INDEX runs_namespace_late_created_idx;
ALTER TABLE runs DROP COLUMN late_at;
