-- +goose Up
-- Log lines of task attempts, written by Python workers through the API.
-- A line is identified by its task attempt (task, fan-out item, attempt)
-- and its sequence number within that attempt: fan-out items share the task
-- id and attempt and number their lines independently.
CREATE TABLE task_logs (
    id           bigserial   PRIMARY KEY,
    namespace_id uuid        NOT NULL,
    run_id       uuid        NOT NULL,
    task_id      text        NOT NULL CHECK (length(task_id) BETWEEN 1 AND 200),
    item_index   integer     CHECK (item_index IS NULL OR item_index >= 0),
    attempt      integer     NOT NULL CHECK (attempt > 0),
    seq          bigint      NOT NULL CHECK (seq >= 0),
    logged_at    timestamptz NOT NULL,
    level        text        NOT NULL CHECK (level IN ('debug', 'info', 'warn', 'error')),
    message      text        NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE
);

-- One row per line (a repeated append is a no-op), and the read order.
CREATE UNIQUE INDEX task_logs_line_idx
    ON task_logs (namespace_id, run_id, task_id, (COALESCE(item_index, -1)), attempt, seq);

-- +goose Down
DROP TABLE task_logs;
