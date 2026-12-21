package postgres

import (
	"context"
	"errors"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/jackc/pgx/v5"
)

// ReadableCellIndex читает ревизию, ID и виды ячеек одним снимком без их содержимого.
func (r *NotebookRepository) ReadableCellIndex(ctx context.Context, id, userID int64) (domain.Content, error) {
	out := domain.Content{Cells: []domain.Cell{}}
	rows, err := r.db.Query(ctx, `SELECT notebooks.revision,c.cell_id,c.kind FROM workspace.notebooks
LEFT JOIN workspace.notebook_cells c ON c.notebook_id=notebooks.id WHERE notebooks.id=$1 AND `+readableCondition+`
ORDER BY c.position`, id, userID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var rev, cellID, kind *string
		if err := rows.Scan(&rev, &cellID, &kind); err != nil {
			return out, err
		}
		found = true
		if rev != nil {
			out.Hash = *rev
		}
		if cellID != nil && kind != nil {
			out.Cells = append(out.Cells, domain.Cell{ID: *cellID, Kind: domain.CellKind(*kind)})
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if !found {
		return out, usecase.ErrNotebookNotFound
	}
	return out, nil
}

// ReadableCell читает одну ячейку с ревизией и позицией из согласованного снимка.
// При превышении outputLimit байт БД возвращает пустой вывод с признаком усечения.
func (r *NotebookRepository) ReadableCell(ctx context.Context, id, userID int64, cellID string, outputLimit int) (domain.CellChange, int, error) {
	var result domain.CellChange
	result.Cell.ID = cellID
	var position int
	err := r.db.QueryRow(ctx, `SELECT COALESCE(notebooks.revision,''),c.position,c.kind,c.source,
CASE WHEN d.outputs_bytes<=$4 THEN d.outputs ELSE '[]'::jsonb END,
d.execution_count,(d.output_truncated OR d.outputs_bytes>$4)
FROM workspace.notebooks
JOIN workspace.notebook_cells c ON c.notebook_id=notebooks.id
JOIN workspace.notebook_cell_data d ON d.notebook_id=c.notebook_id AND d.cell_id=c.cell_id
WHERE notebooks.id=$1 AND c.cell_id=$3 AND `+readableCondition,
		id, userID, cellID, outputLimit).Scan(&result.Hash, &position, &result.Cell.Kind, &result.Cell.Source,
		&result.Cell.Outputs, &result.Cell.ExecutionCount, &result.Cell.OutputTruncated)
	if errors.Is(err, pgx.ErrNoRows) {
		err = usecase.ErrCellNotFound
	}
	return result, position, err
}
