-- +goose Up
-- Deleting a job marks it deleted: its versions are immutable and its runs
-- stay readable, so nothing is removed. A deleted job's name is free again;
-- a later deploy of that name creates a new job. Names are unique among
-- live jobs only.
ALTER TABLE jobs ADD COLUMN deleted_at timestamptz;
ALTER TABLE jobs DROP CONSTRAINT jobs_namespace_id_name_key;
CREATE UNIQUE INDEX jobs_namespace_name_live_idx ON jobs (namespace_id, name) WHERE deleted_at IS NULL;

-- +goose Down
-- Fails when a name was reused after a delete: two rows would share it.
DROP INDEX jobs_namespace_name_live_idx;
ALTER TABLE jobs ADD CONSTRAINT jobs_namespace_id_name_key UNIQUE (namespace_id, name);
ALTER TABLE jobs DROP COLUMN deleted_at;
