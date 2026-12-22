-- Покрывающий индекс для повторного замера чтения списка блокнотов.
CREATE INDEX notebooks_covering_idx
    ON notebooks (owner_id, updated_at DESC) INCLUDE (id, name, cells_count);
