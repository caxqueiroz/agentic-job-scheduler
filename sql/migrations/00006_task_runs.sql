-- +goose Up
-- Task attempts of a run. The orchestrator fills this index from workflow
-- events; the API only reads it.
CREATE TABLE task_runs (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id uuid        NOT NULL,
    run_id       uuid        NOT NULL,
    task_id      text        NOT NULL CHECK (length(task_id) BETWEEN 1 AND 200),
    attempt      integer     NOT NULL DEFAULT 1 CHECK (attempt > 0),
    status       text        NOT NULL CHECK (status IN (
        'pending', 'running', 'succeeded', 'failed', 'cancelled', 'skipped'
    )),
    started_at   timestamptz,
    finished_at  timestamptz,
    error        text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE,
    UNIQUE (run_id, task_id, attempt)
);

CREATE INDEX task_runs_namespace_run_idx ON task_runs (namespace_id, run_id, created_at, task_id, attempt);

-- +goose Down
DROP TABLE task_runs;
