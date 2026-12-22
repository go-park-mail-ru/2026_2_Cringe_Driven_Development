-- Тот же SELECT и сортировка, что у GET /api/v1/notebooks.
-- Выбрать одного из пользователей с медианным числом блокнотов.
SELECT owner_id
FROM notebooks
GROUP BY owner_id
ORDER BY count(*), owner_id
OFFSET (SELECT count(DISTINCT owner_id) / 2 FROM notebooks)
LIMIT 1
\gset

SET ROLE cellestial_app;
PREPARE list_notebooks(bigint) AS
SELECT id, name, cells_count, updated_at
FROM notebooks
WHERE owner_id = $1
ORDER BY updated_at DESC;
EXPLAIN (ANALYZE, BUFFERS, TIMING OFF) EXECUTE list_notebooks(:owner_id);
