-- +goose Up
-- ListWaitingRuns starts from the event waits that are open, per namespace.
CREATE INDEX event_waits_waiting_idx ON event_waits (namespace_id, run_id) WHERE status = 'waiting';

-- +goose Down
DROP INDEX event_waits_waiting_idx;
