-- +goose Up
-- Slack alert settings, one row per namespace. slack_url_sealed is the
-- webhook URL sealed with AES-256-GCM under AJS_SECRET_KEY (the namespace
-- ID's bytes as additional data); only its host is stored in the clear.
-- events lists the alerts the namespace wants; jobs, when not empty, limits
-- run alerts to those job names.
CREATE TABLE notification_settings (
    namespace_id     uuid        PRIMARY KEY REFERENCES namespaces (id) ON DELETE CASCADE,
    slack_url_sealed bytea       NOT NULL,
    slack_host       text        NOT NULL,
    events           text[]      NOT NULL,
    jobs             text[]      NOT NULL DEFAULT '{}',
    updated_at       timestamptz NOT NULL DEFAULT now()
);

-- The alert outbox. A row is written in the same statement as the change it
-- reports and sent later; dedupe_key makes retries and replays alert once:
-- run_late:<run_id>, run_failed:<run_id>,
-- calendar_coverage_ending:<calendar_id>:<holidays_through or none>.
-- Each row is about one run or one calendar.
CREATE TABLE notifications (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id     uuid        NOT NULL,
    event            text        NOT NULL CHECK (event IN ('run_late', 'run_failed', 'calendar_coverage_ending')),
    dedupe_key       text        NOT NULL,
    run_id           uuid,
    calendar_id      uuid,
    status           text        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed', 'dropped')),
    attempts         int         NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL DEFAULT now(),
    created_at       timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz,
    last_status_code int,
    UNIQUE (namespace_id, dedupe_key),
    CHECK ((run_id IS NULL) <> (calendar_id IS NULL)),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE,
    FOREIGN KEY (namespace_id, calendar_id) REFERENCES calendars (namespace_id, id) ON DELETE CASCADE
);

CREATE INDEX notifications_due_idx ON notifications (namespace_id, next_attempt_at) WHERE status = 'pending';

-- +goose Down
DROP TABLE notifications;
DROP TABLE notification_settings;
