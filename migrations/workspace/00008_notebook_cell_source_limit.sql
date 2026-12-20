-- +goose Up
ALTER TABLE workspace.notebook_cells
    DROP CONSTRAINT notebook_cells_source_check,
    ADD CONSTRAINT notebook_cells_source_check CHECK (octet_length(source) <= 1048576);

-- +goose Down
ALTER TABLE workspace.notebook_cells
    DROP CONSTRAINT notebook_cells_source_check,
    ADD CONSTRAINT notebook_cells_source_check CHECK (octet_length(source) <= 65536);
