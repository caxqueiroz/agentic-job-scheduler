-- +goose Up
-- ListJobEventWaits lists one job's waits newest started first.
CREATE INDEX event_waits_job_started_idx ON event_waits (namespace_id, job_id, started_at DESC);

-- +goose Down
DROP INDEX event_waits_job_started_idx;
