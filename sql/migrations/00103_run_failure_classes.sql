-- +goose Up
-- The stored cause of each failed run, for the Insights page and the runs
-- failure-cause filter. The API's background classifier fills it with
-- explain.Failure (never a language model). failure_class is the
-- ajs.v1.FailureClass enum number; task_id is the failed task, or empty.
CREATE TABLE run_failure_classes (
    namespace_id  uuid        NOT NULL,
    run_id        uuid        NOT NULL,
    failure_class smallint    NOT NULL,
    task_id       text        NOT NULL DEFAULT '',
    classified_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace_id, run_id),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE run_failure_classes;
