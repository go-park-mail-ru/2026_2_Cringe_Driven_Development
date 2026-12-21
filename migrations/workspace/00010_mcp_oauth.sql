-- +goose Up
CREATE TABLE workspace.mcp_consents (
    id text PRIMARY KEY,
    request jsonb NOT NULL,
    user_id bigint,
    notebook_id bigint REFERENCES workspace.notebooks(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    CHECK ((user_id IS NULL) = (notebook_id IS NULL))
);
CREATE INDEX mcp_consents_expiry ON workspace.mcp_consents (expires_at);

CREATE TABLE workspace.mcp_grants (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL,
    notebook_id bigint NOT NULL REFERENCES workspace.notebooks(id) ON DELETE CASCADE,
    client_id text NOT NULL,
    resource text NOT NULL,
    redirect_uri text NOT NULL,
    challenge text NOT NULL,
    scope smallint NOT NULL CHECK (scope IN (1, 3, 5, 7)),
    code_hash bytea NOT NULL UNIQUE,
    code_expires_at timestamptz NOT NULL,
    token_hash bytea UNIQUE,
    token_expires_at timestamptz,
    CHECK ((token_hash IS NULL) = (token_expires_at IS NULL))
);
CREATE INDEX mcp_grants_user ON workspace.mcp_grants (user_id, id);
CREATE INDEX mcp_grants_expiry ON workspace.mcp_grants ((COALESCE(token_expires_at, code_expires_at)));

-- +goose Down
DROP TABLE workspace.mcp_grants;
DROP TABLE workspace.mcp_consents;
