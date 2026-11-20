-- +goose Up
-- Token use and cost of a task attempt (LLM tasks), and the error type of a
-- failed attempt. Cost is in pico-USD (1e-12 USD), so prices with up to six
-- decimals per million tokens stay exact. cost_pusd is NULL when a call had
-- no configured price; cost_complete is then false.
ALTER TABLE task_runs
    ADD COLUMN input_tokens  bigint  NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    ADD COLUMN output_tokens bigint  NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    ADD COLUMN cost_pusd     bigint  CHECK (cost_pusd >= 0),
    ADD COLUMN cost_complete boolean NOT NULL DEFAULT true,
    ADD COLUMN model         text,
    ADD COLUMN provider      text,
    ADD COLUMN llm_calls     jsonb,
    ADD COLUMN error_type    text;

-- An approval task waits for a decision.
ALTER TABLE task_runs DROP CONSTRAINT task_runs_status_check;
ALTER TABLE task_runs ADD CONSTRAINT task_runs_status_check CHECK (status IN (
    'pending', 'running', 'waiting', 'succeeded', 'failed', 'cancelled', 'skipped'
));

-- +goose Down
UPDATE task_runs SET status = 'running' WHERE status = 'waiting';
ALTER TABLE task_runs DROP CONSTRAINT task_runs_status_check;
ALTER TABLE task_runs ADD CONSTRAINT task_runs_status_check CHECK (status IN (
    'pending', 'running', 'succeeded', 'failed', 'cancelled', 'skipped'
));
ALTER TABLE task_runs
    DROP COLUMN error_type,
    DROP COLUMN llm_calls,
    DROP COLUMN provider,
    DROP COLUMN model,
    DROP COLUMN cost_complete,
    DROP COLUMN cost_pusd,
    DROP COLUMN output_tokens,
    DROP COLUMN input_tokens;
