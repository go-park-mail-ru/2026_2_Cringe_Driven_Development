-- +goose Up
-- Existing consent covers one notebook. A new approval is required for account access.
DELETE FROM workspace.mcp_grants;
DELETE FROM workspace.mcp_consents;
ALTER TABLE workspace.mcp_grants DROP COLUMN notebook_id, DROP COLUMN scope;
ALTER TABLE workspace.mcp_consents DROP COLUMN notebook_id;

-- +goose Down
DELETE FROM workspace.mcp_grants;
DELETE FROM workspace.mcp_consents;
ALTER TABLE workspace.mcp_grants
    ADD COLUMN notebook_id bigint NOT NULL REFERENCES workspace.notebooks(id) ON DELETE CASCADE,
    ADD COLUMN scope smallint NOT NULL CHECK (scope IN (1, 3, 5, 7));
ALTER TABLE workspace.mcp_consents
    ADD COLUMN notebook_id bigint REFERENCES workspace.notebooks(id) ON DELETE CASCADE,
    ADD CHECK ((user_id IS NULL) = (notebook_id IS NULL));
