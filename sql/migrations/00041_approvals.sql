-- +goose Up
-- Approval steps of runs. The orchestrator fills this index from the
-- workflow, which owns the decision; the API reads it to answer quickly and
-- never treats it as the source of truth.
CREATE TABLE approvals (
    namespace_id       uuid        NOT NULL,
    run_id             uuid        NOT NULL,
    task_id            text        NOT NULL CHECK (length(task_id) BETWEEN 1 AND 200),
    message            text        NOT NULL DEFAULT '',
    status             text        NOT NULL CHECK (status IN (
        'waiting', 'approved', 'rejected', 'timed_out', 'cancelled'
    )),
    on_timeout         text        NOT NULL DEFAULT 'reject' CHECK (on_timeout IN ('approve', 'reject')),
    expires_at         timestamptz,
    requested_at       timestamptz NOT NULL,
    -- Who decided: the API token's id and name. Never the token itself.
    -- Both are NULL for a timeout or a cancellation.
    decided_by_token_id uuid,
    decided_by_name    text,
    decided_at         timestamptz,
    comment            text,
    request_id         text,
    PRIMARY KEY (run_id, task_id),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE
);

CREATE INDEX approvals_namespace_status_idx ON approvals (namespace_id, status, requested_at);

-- +goose Down
DROP TABLE approvals;
