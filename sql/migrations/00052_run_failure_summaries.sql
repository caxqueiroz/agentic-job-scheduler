-- +goose Up
-- Language model summaries of failure explanations (off by default). Keyed
-- by the hash of the redacted explanation the summary was made from, so a
-- page reload does not call the model again and a changed explanation gets
-- a new summary.
CREATE TABLE run_failure_summaries (
    namespace_id     uuid        NOT NULL,
    run_id           uuid        NOT NULL,
    explanation_hash text        NOT NULL CHECK (length(explanation_hash) = 64),
    summary          text        NOT NULL,
    provider         text        NOT NULL DEFAULT '',
    model            text        NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace_id, run_id, explanation_hash),
    FOREIGN KEY (namespace_id, run_id) REFERENCES runs (namespace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE run_failure_summaries;
