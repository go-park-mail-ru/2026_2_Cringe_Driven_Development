package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceguard"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// periodAt возвращает оплаченный период либо часть календарного месяца Free.
func periodAt(ctx context.Context, tx pgx.Tx, owner int64, at time.Time) (D.UsagePeriod, error) {
	at = at.UTC()
	start := time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
	free, _ := billing.FindPlan("free")
	p := D.UsagePeriod{Plan: free.ID, Start: start, End: start.AddDate(0, 1, 0), Limit: free.Limit}
	var plan *string
	var paidStart, paidEnd, prevEnd, nextStart *time.Time
	err := tx.QueryRow(ctx, `SELECT e.plan,e.starts_at,e.ends_at,
 (SELECT max(ends_at) FROM workspace.runtime_entitlements WHERE owner_id=$1 AND ends_at<=$2),
 (SELECT min(starts_at) FROM workspace.runtime_entitlements WHERE owner_id=$1 AND starts_at>$2)
 FROM (SELECT 1) x LEFT JOIN LATERAL
 (SELECT plan,starts_at,ends_at FROM workspace.runtime_entitlements
 WHERE owner_id=$1 AND starts_at<=$2 AND ends_at>$2 ORDER BY starts_at DESC LIMIT 1) e ON true`, owner, at).
		Scan(&plan, &paidStart, &paidEnd, &prevEnd, &nextStart)
	if err != nil {
		return p, err
	}
	if plan != nil {
		p.Plan, p.Start, p.End = *plan, *paidStart, *paidEnd
		tariff, _ := billing.FindPlan(*plan)
		p.Limit = tariff.Limit
	} else {
		if prevEnd != nil && prevEnd.After(p.Start) {
			p.Start = *prevEnd
		}
		if nextStart != nil && nextStart.Before(p.End) {
			p.End = *nextStart
		}
	}
	return p, nil
}

// usedBefore суммирует закрытые интервалы до at, исключая текущую сессию.
func usedBefore(ctx context.Context, tx pgx.Tx, owner int64, p D.UsagePeriod, at time.Time, exclude uuid.UUID) (time.Duration, error) {
	var micros int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(extract(epoch FROM
 (LEAST(ended_at,$3)-GREATEST(ready_at,$2)))*1000000),0)::bigint
 FROM workspace.runtime_usage WHERE owner_id=$1 AND ready_at<$3 AND ended_at>$2 AND session_id<>$4`,
		owner, p.Start, at, exclude).Scan(&micros)
	return time.Duration(micros) * time.Microsecond, err
}

// databaseTime берёт время после получения блокировок транзакции.
func databaseTime(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var at time.Time
	err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&at)
	return at.UTC(), err
}

// quotaDeadline возвращает первый дедлайн сессии, в том числе в пропущенном периоде.
func quotaDeadline(ctx context.Context, tx pgx.Tx, owner int64, id uuid.UUID, ready, now time.Time) (time.Time, error) {
	for at := ready; ; {
		p, err := periodAt(ctx, tx, owner, at)
		if err != nil {
			return time.Time{}, err
		}
		used, err := usedBefore(ctx, tx, owner, p, at, id)
		if err != nil {
			return time.Time{}, err
		}
		deadline := at.Add(max(0, p.Limit-used))
		if deadline.Before(p.End) {
			return deadline, nil
		}
		if now.Before(p.End) {
			return p.End, nil
		}
		at = p.End
	}
}

// checkExecutionQuota использует тот же дедлайн, что штатная проверка worker.
func checkExecutionQuota(ctx context.Context, tx pgx.Tx, session D.Session) error {
	var ready *time.Time
	err := tx.QueryRow(ctx, "SELECT ready_at FROM workspace.runtime_usage WHERE session_id=$1", session.ID).Scan(&ready)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && ready == nil {
		return nil
	}
	if err != nil {
		return err
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return err
	}
	deadline, err := quotaDeadline(ctx, tx, session.OwnerID, session.ID, *ready, now)
	if err == nil && !deadline.After(now) {
		return D.ErrQuotaExhausted
	}
	return err
}

// EnforceQuota фиксирует исчерпание под lease перед обращением к агенту.
func (s *Store) EnforceQuota(ctx context.Context, l D.Lease) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = workspaceguard.Lock(ctx, tx, l.Session.OwnerID); err != nil {
		return false, err
	}
	var ready *time.Time
	err = tx.QueryRow(ctx, "SELECT ready_at FROM workspace.runtime_usage WHERE session_id=$1", l.Session.ID).Scan(&ready)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && ready == nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return false, err
	}
	deadline, err := quotaDeadline(ctx, tx, l.Session.OwnerID, l.Session.ID, *ready, now)
	if err != nil || deadline.After(now) {
		return false, err
	}
	// Удерживаем блокировку пользователя до сохранения перехода и интервала.
	v := l.Session
	v.State, v.Stage, v.Reason = D.Stopping, "stopping", D.QuotaExhausted
	v.NextCheck = now
	err = s.saveLocked(ctx, tx, l, v, true)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// recordUsage открывает и закрывает интервал в одной транзакции с переходом сессии.
func recordUsage(ctx context.Context, tx pgx.Tx, v *D.Session) error {
	var ready *time.Time
	var ended *time.Time
	err := tx.QueryRow(ctx, "SELECT ready_at,ended_at FROM workspace.runtime_usage WHERE session_id=$1", v.ID).Scan(&ready, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || ended != nil {
		return err
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return err
	}
	if v.State == D.Ready || (v.State == D.Reconnecting && ready != nil) {
		start := now
		if ready != nil {
			start = *ready
		}
		deadline, deadlineErr := quotaDeadline(ctx, tx, v.OwnerID, v.ID, start, now)
		if deadlineErr != nil {
			return deadlineErr
		}
		if !deadline.After(now) {
			v.State, v.Stage, v.Reason = D.Stopping, "stopping", D.QuotaExhausted
		} else {
			if v.NextCheck.IsZero() || deadline.Before(v.NextCheck) {
				v.NextCheck = deadline
			}
			if ready == nil {
				_, err = tx.Exec(ctx, "UPDATE workspace.runtime_usage SET ready_at=$2 WHERE session_id=$1", v.ID, now)
			}
			return err
		}
	}
	if v.State != D.Stopping && v.State.Active() {
		return nil
	}
	end := now
	if !v.ObservedStopAt.IsZero() && v.ObservedStopAt.Before(end) {
		end = v.ObservedStopAt
	}
	if ready != nil {
		deadline, deadlineErr := quotaDeadline(ctx, tx, v.OwnerID, v.ID, *ready, end)
		if deadlineErr != nil {
			return deadlineErr
		}
		if !deadline.After(end) {
			end = deadline
			v.Reason = D.QuotaExhausted
			if !v.State.Active() {
				v.State, v.Stage = D.Stopped, "stopped"
			}
		}
	}
	_, err = tx.Exec(ctx, `UPDATE workspace.runtime_usage SET ended_at=GREATEST(COALESCE(ready_at,started_at),$2),
 recorded_end_at=$3,stop_reason=$4 WHERE session_id=$1 AND ended_at IS NULL`, v.ID, end, now, D.RuntimeStopReason(v.Reason))
	return err
}

// usageSnapshot фиксирует период и время после получения блокировки владельца.
func usageSnapshot(ctx context.Context, tx pgx.Tx, owner int64, asOf time.Time, fixed *D.UsagePeriod, out *D.UsageSnapshot) error {
	// Время снимка берётся после барьера записей владельца. Транзакция,
	// начатая до снимка, не сможет добавить запись задним числом при пагинации.
	if _, err := workspaceguard.Actor(ctx, tx, owner); err != nil {
		return err
	}
	now, err := databaseTime(ctx, tx)
	if err != nil {
		return err
	}
	if asOf.IsZero() {
		asOf = now
	}
	if asOf.After(now) {
		return D.ErrInvalid
	}
	out.AsOf = asOf
	if fixed != nil {
		out.Period = *fixed
	} else {
		out.Period, err = periodAt(ctx, tx, owner, asOf)
		if err != nil {
			return err
		}
	}
	return nil
}

const usageProjection = `SELECT u.session_id,u.notebook_id,u.notebook_title,
 EXISTS(SELECT 1 FROM workspace.notebooks n WHERE n.id=u.notebook_id AND n.owner_id=u.owner_id),
 u.started_at,CASE WHEN u.ready_at<=$2 THEN u.ready_at END,
 CASE WHEN u.recorded_end_at<=$2 THEN u.ended_at END,
 CASE WHEN u.recorded_end_at<=$2 THEN COALESCE(u.stop_reason,'') ELSE '' END
`

// UsageSummary читает интервалы, способные повлиять на график и текущую квоту.
func (s *Store) UsageSummary(ctx context.Context, owner int64) (D.UsageSnapshot, error) {
	var out D.UsageSnapshot
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = usageSnapshot(ctx, tx, owner, time.Time{}, nil, &out); err != nil {
		return out, err
	}
	out.Rows, err = currentUsageRows(ctx, tx, owner, out.AsOf, out.Period.Start)
	if err != nil {
		return out, err
	}
	active, err := readSession(tx.QueryRow(ctx, `SELECT s.data FROM workspace.user_guards g
 JOIN workspace.runtime_sessions s ON s.id=g.active_session_id WHERE g.user_id=$1`, owner))
	if err == nil {
		out.Active = &active
	} else if !errors.Is(err, D.ErrNotFound) {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// currentUsageRows читает интервалы действующего периода под барьером владельца.
func currentUsageRows(ctx context.Context, tx pgx.Tx, owner int64, asOf, start time.Time) ([]D.UsageRow, error) {
	rows, err := tx.Query(ctx, usageProjection+` FROM workspace.runtime_usage u WHERE u.owner_id=$1 AND u.started_at<=$2
 AND u.ready_at IS NOT NULL AND (u.ended_at IS NULL OR u.ended_at>$3)
 ORDER BY u.started_at DESC,u.session_id DESC`, owner, asOf, start)
	if err != nil {
		return nil, err
	}
	result, err := readUsageRows(rows)
	if err != nil {
		return nil, err
	}
	return result, capUsageRows(ctx, tx, owner, asOf, result)
}

// readUsageRows читает интервалы и освобождает результат запроса.
func readUsageRows(rows pgx.Rows) ([]D.UsageRow, error) {
	var result []D.UsageRow
	var err error
	for rows.Next() {
		var r D.UsageRow
		if err = rows.Scan(&r.ID, &r.NotebookID, &r.Title, &r.Accessible, &r.Start, &r.Ready, &r.End, &r.Reason); err != nil {
			rows.Close()
			return nil, err
		}
		result = append(result, r)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// capUsageRows ограничивает незакрытые на момент снимка интервалы дедлайном квоты.
func capUsageRows(ctx context.Context, tx pgx.Tx, owner int64, asOf time.Time, rows []D.UsageRow) error {
	for i := range rows {
		r := &rows[i]
		if r.Ready == nil || r.End != nil {
			continue
		}
		deadline, err := quotaDeadline(ctx, tx, owner, r.ID, *r.Ready, asOf)
		if err != nil {
			return err
		}
		if !deadline.After(asOf) {
			r.End = &deadline
			r.Reason = D.QuotaExhausted
		}
	}
	return nil
}

// AddPaidPeriod сохраняет подтверждённый период в транзакции подписки #200.
// Вызывающая сторона владеет транзакцией оплаты. Пересечение периодов отклоняет БД.
func AddPaidPeriod(ctx context.Context, tx pgx.Tx, owner int64, plan string, start, end time.Time) error {
	guard, err := workspaceguard.Actor(ctx, tx, owner)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO workspace.runtime_entitlements(owner_id,plan,starts_at,ends_at)
 VALUES($1,$2,$3,$4)`, owner, plan, start, end); err != nil {
		return err
	}
	if guard.ActiveSessionID != nil {
		_, err = tx.Exec(ctx, `UPDATE workspace.runtime_sessions SET next_check=clock_timestamp(),
 lease_until='-infinity',lease_version=lease_version+1 WHERE id=$1`, guard.ActiveSessionID)
	}
	return err
}
