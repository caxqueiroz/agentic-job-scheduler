-- +goose Up
-- The last successful pass of each background loop, one row per component
-- and API replica. Health shows the newest row per component. interval_ms
-- is the loop's own interval, so a reader knows what "3 intervals" means.
CREATE TABLE component_heartbeats (
    component   text        NOT NULL CHECK (component IN ('run_reconciler', 'schedule_reconciler', 'slack_sender')),
    replica_id  uuid        NOT NULL,
    interval_ms bigint      NOT NULL CHECK (interval_ms > 0),
    last_ok_at  timestamptz NOT NULL,
    PRIMARY KEY (component, replica_id)
);

-- +goose Down
DROP TABLE component_heartbeats;
