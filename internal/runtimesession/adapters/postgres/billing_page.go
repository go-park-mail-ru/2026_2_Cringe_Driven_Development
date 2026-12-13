package postgres

import (
	"context"
	"errors"
	"time"

	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// UsagePage читает до limit строк истории владельца после after (UUID последней
// сессии предыдущей страницы). Нулевые asOf и after начинают новый снимок,
// fixed сохраняет границы периода из курсора. Исчезнувшая позиция даёт ErrInvalid.
func (s *Store) UsagePage(ctx context.Context, owner int64, asOf time.Time, fixed *D.UsagePeriod, after uuid.UUID, limit int) (D.UsagePage, error) {
	var out D.UsagePage
	if limit < 1 || limit > 100 {
		return out, D.ErrInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var snapshot D.UsageSnapshot
	if err = usageSnapshot(ctx, tx, owner, asOf, fixed, &snapshot); err != nil {
		return out, err
	}
	out.Period, out.AsOf = snapshot.Period, snapshot.AsOf

	query := usageProjection + ` FROM workspace.runtime_usage u WHERE u.owner_id=$1 AND u.started_at<=$2`
	args := []any{owner, out.AsOf, limit + 1}
	if after != uuid.Nil {
		var start time.Time
		err = tx.QueryRow(ctx, `SELECT started_at FROM workspace.runtime_usage
 WHERE session_id=$1 AND owner_id=$2 AND started_at<=$3`, after, owner, out.AsOf).Scan(&start)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, D.ErrInvalid
		}
		if err != nil {
			return out, err
		}
		query += ` AND (u.started_at,u.session_id)<($4,$5)`
		args = append(args, start, after)
	}
	rows, err := tx.Query(ctx, query+` ORDER BY u.started_at DESC,u.session_id DESC LIMIT $3`, args...)
	if err != nil {
		return out, err
	}
	out.Rows, err = readUsageRows(rows)
	if err != nil {
		return out, err
	}
	out.HasMore = len(out.Rows) > limit
	if out.HasMore {
		out.Rows = out.Rows[:limit]
		oldest := out.Rows[limit-1]
		out.OlderBilled, err = olderUsage(ctx, tx, owner, out, oldest)
		if err != nil {
			return out, err
		}
	}
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM workspace.runtime_usage
 WHERE owner_id=$1 AND started_at<=$2`, owner, out.AsOf).Scan(&out.Total); err != nil {
		return out, err
	}
	if err = capUsageRows(ctx, tx, owner, out.AsOf, out.Rows); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// olderUsage суммирует закрытые интервалы в PostgreSQL с точностью до микросекунды.
// Для открытых на момент снимка интервалов применяет тот же дедлайн, что и для страницы.
func olderUsage(ctx context.Context, tx pgx.Tx, owner int64, page D.UsagePage, oldest D.UsageRow) (time.Duration, error) {
	const eligible = ` FROM workspace.runtime_usage u WHERE u.owner_id=$1 AND u.started_at<=$2
 AND (u.started_at,u.session_id)<($3,$4) AND u.ready_at<LEAST($2,$6::timestamptz)
 AND LEAST($2,$6)>$5::timestamptz`
	args := []any{owner, page.AsOf, oldest.Start, oldest.ID, page.Period.Start, page.Period.End}
	var micros int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(extract(epoch FROM
 (LEAST(u.ended_at,$2,$6)-GREATEST(u.ready_at,$5)))*1000000),0)::bigint`+eligible+
		` AND u.recorded_end_at<=$2 AND u.ended_at>$5`, args...).Scan(&micros)
	if err != nil {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT u.session_id,u.ready_at`+eligible+
		` AND (u.recorded_end_at IS NULL OR u.recorded_end_at>$2 OR u.ended_at IS NULL)`, args...)
	if err != nil {
		return 0, err
	}
	open, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (D.UsageRow, error) {
		var r D.UsageRow
		scanErr := row.Scan(&r.ID, &r.Ready)
		return r, scanErr
	})
	if err != nil {
		return 0, err
	}
	if err = capUsageRows(ctx, tx, owner, page.AsOf, open); err != nil {
		return 0, err
	}
	sum := time.Duration(micros) * time.Microsecond
	for _, r := range open {
		sum += r.Billed(page.Period.Start, page.Period.End, page.AsOf)
	}
	return sum, nil
}
