-- +goose Up
-- ListJobEventWaits lists one job's waits newest started first.
CREATE INDEX event_waits_job_started_idx ON event_waits (namespace_id, job_id, started_at DESC);
-- ListJobEvents without a name filter reads one job's events newest first;
-- job_events_lookup_idx has the name before the time and cannot serve that order.
CREATE INDEX job_events_job_received_idx ON job_events (namespace_id, job_id, received_at DESC, id DESC);

-- +goose Down
DROP INDEX job_events_job_received_idx;
DROP INDEX event_waits_job_started_idx;
