-- +goose Up
-- The failure classifier claims one namespace's failed runs at a time, newest
-- settled first (COALESCE(finished_at, created_at), then id), below a keyset
-- cursor while it drains the backlog and above a recent time once drained.
-- This index serves all three conditions; it replaces 00104's, which had no
-- namespace and no id, so the claim could not seek to its cursor.
CREATE INDEX runs_failed_settled_idx ON runs (namespace_id, (COALESCE(finished_at, created_at)) DESC, id DESC)
    WHERE status = 'failed';
DROP INDEX runs_failed_finished_idx;

-- +goose Down
CREATE INDEX runs_failed_finished_idx ON runs (finished_at DESC NULLS LAST) WHERE status = 'failed';
DROP INDEX runs_failed_settled_idx;
