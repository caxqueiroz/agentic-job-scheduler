-- +goose Up
-- Each deploy is an immutable job version: the spec (JSON) and a code
-- reference (container image or package version).
CREATE TABLE job_versions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id uuid        NOT NULL,
    job_id       uuid        NOT NULL,
    version      integer     NOT NULL CHECK (version > 0),
    spec         jsonb       NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    code_ref     text        NOT NULL CHECK (length(code_ref) BETWEEN 1 AND 1000),
    spec_digest  bytea       NOT NULL CHECK (length(spec_digest) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (namespace_id, job_id) REFERENCES jobs (namespace_id, id) ON DELETE RESTRICT,
    UNIQUE (job_id, version),
    UNIQUE (namespace_id, job_id, id)
);

-- +goose StatementBegin
CREATE FUNCTION job_versions_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'job versions are immutable' USING ERRCODE = 'restrict_violation';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER job_versions_immutable
    BEFORE UPDATE OR DELETE ON job_versions
    FOR EACH ROW EXECUTE FUNCTION job_versions_immutable();

-- +goose Down
DROP TABLE job_versions;
DROP FUNCTION job_versions_immutable();
