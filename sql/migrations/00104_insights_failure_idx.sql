-- +goose Up
-- The failure classifier's ClaimUnclassifiedFailedRuns walks failed runs
-- across namespaces, newest finished first; without this it scans all of runs.
CREATE INDEX runs_failed_finished_idx ON runs (finished_at DESC NULLS LAST) WHERE status = 'failed';

-- +goose Down
DROP INDEX runs_failed_finished_idx;
