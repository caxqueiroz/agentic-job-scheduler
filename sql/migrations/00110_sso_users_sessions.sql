-- +goose Up
-- Human users signing in via OIDC single sign-on. Permissions live in OpenFGA,
-- never in a membership table here.
CREATE TABLE users (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    email          text        NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    display_name   text        NOT NULL CHECK (length(display_name) BETWEEN 1 AND 200),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    provisioned_at timestamptz,
    disabled_at    timestamptz
);

CREATE UNIQUE INDEX users_email_lower_idx ON users (lower(email));

-- External OIDC identities linked to a user. Keyed strictly on (provider, subject).
CREATE TABLE user_identities (
    id         uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    provider   text        NOT NULL CHECK (provider ~ '^[a-z0-9][a-z0-9-]{0,31}$'),
    subject    text        NOT NULL CHECK (length(subject) BETWEEN 1 AND 255),
    email      text        NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, subject)
);

CREATE INDEX user_identities_user_idx ON user_identities (user_id);

-- Browser sessions backed by HttpOnly cookies. Only the SHA-256 hash is stored.
CREATE TABLE user_sessions (
    id           uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    namespace_id uuid        REFERENCES namespaces (id) ON DELETE SET NULL,
    session_hash bytea       NOT NULL UNIQUE CHECK (length(session_hash) = 32),
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    revoked_at   timestamptz
);

CREATE INDEX user_sessions_user_idx ON user_sessions (user_id) WHERE revoked_at IS NULL;
CREATE INDEX user_sessions_expires_idx ON user_sessions (expires_at) WHERE revoked_at IS NULL;

-- Track human approvers and event senders alongside API tokens.
ALTER TABLE approvals
    ADD COLUMN decided_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;

ALTER TABLE job_events
    ADD COLUMN sent_by_user_id uuid REFERENCES users (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE job_events DROP COLUMN sent_by_user_id;
ALTER TABLE approvals DROP COLUMN decided_by_user_id;
DROP TABLE user_sessions;
DROP TABLE user_identities;
DROP TABLE users;
