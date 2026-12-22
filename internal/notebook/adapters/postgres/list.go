package postgres

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

// ListPage читает счётчики и до Limit+1 карточек, доступных пользователю userID из одного снимка.
func (r *NotebookRepository) ListPage(ctx context.Context, userID int64, q usecase.ListQuery) (usecase.ListRows, error) {
	result := usecase.ListRows{Items: []domain.NotebookSummary{}}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
		return result, err
	}
	args := []any{userID}
	const source = ` FROM workspace.notebooks n
		LEFT JOIN workspace.notebook_readers nr ON nr.notebook_id=n.id AND nr.user_id=$1
			AND nr.role IN ('viewer','commenter')
		WHERE (n.owner_id=$1 OR nr.user_id IS NOT NULL)`
	filter := "TRUE"
	if q.Search != "" {
		pattern := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q.Search)
		args = append(args, "%"+pattern+"%")
		filter = `n.name ILIKE $2 ESCAPE E'\\'`
	}
	switch q.Access {
	case usecase.ListAccessOwned:
		filter += " AND n.owner_id=$1"
	case usecase.ListAccessSharedWithMe:
		filter += " AND n.owner_id<>$1"
	}
	if err = tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE `+filter+`) `+source, args...).Scan(&result.TotalCount, &result.MatchedCount); err != nil {
		return result, err
	}
	// Reserve stable parameter numbers for the optional search and position.
	pageArgs := []any{userID}
	where := " AND " + filter
	if q.Search != "" {
		pageArgs = append(pageArgs, args[1])
	}
	if q.After != nil {
		n := len(pageArgs) + 1
		where += fmt.Sprintf(" AND (n.updated_at,n.id) < ($%d,$%d)", n, n+1)
		pageArgs = append(pageArgs, q.After.UpdatedAt, q.After.ID)
	}
	pageArgs = append(pageArgs, q.Limit+1)
	// Сначала выделяем страницу, чтобы считать комментарии и проверять читателей только у её блокнотов.
	query := `WITH page AS (
		SELECT n.id,n.name,n.cells_count,n.preview_code,n.updated_at,n.owner_id,
			CASE WHEN n.owner_id=$1 THEN 'owner' ELSE nr.role END AS role,
			n.link_token IS NOT NULL AS has_link
		` + source + where + `
		ORDER BY updated_at DESC,id DESC LIMIT $` + strconv.Itoa(len(pageArgs)) + `
	), comment_counts AS (
		SELECT c.notebook_id,count(*) AS total
		FROM workspace.cell_comments c JOIN page p ON p.id=c.notebook_id
		GROUP BY c.notebook_id
	)
	SELECT p.id,p.name,p.cells_count,p.preview_code,p.updated_at,COALESCE(cc.total,0),p.owner_id,p.role,
		p.owner_id<>$1 OR p.has_link OR EXISTS (SELECT 1 FROM workspace.notebook_readers r WHERE r.notebook_id=p.id) AS is_shared
	FROM page p LEFT JOIN comment_counts cc ON cc.notebook_id=p.id
	ORDER BY p.updated_at DESC,p.id DESC`
	rows, err := tx.Query(ctx, query, pageArgs...)
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var n domain.NotebookSummary
		if err = rows.Scan(&n.ID, &n.Name, &n.CellsCount, &n.PreviewCode, &n.UpdatedAt, &n.CommentsCount, &n.OwnerID, &n.Role, &n.IsShared); err != nil {
			rows.Close()
			return result, err
		}
		result.Items = append(result.Items, n)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return result, err
	}
	if err = tx.Commit(ctx); err != nil {
		return result, err
	}
	return result, nil
}
