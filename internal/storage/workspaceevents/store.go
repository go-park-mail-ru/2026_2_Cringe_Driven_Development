// Package workspaceevents читает компактный транзакционный журнал SSE.
package workspaceevents

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Kind определяет область последовательности PostgreSQL.
type Kind int16

const (
	Documents Kind = 1
	Runtime   Kind = 2
	Slot      Kind = 3
)

// Stream идентифицирует журнал. Для runtime ID обозначает владельца, а NotebookID — блокнот.
type Stream struct {
	Kind       Kind
	ID         int64
	NotebookID int64
}

// Bounds содержит последнюю запись и последнюю удалённую позицию.
type Bounds struct {
	Head  int64
	Floor int64
}

// Record содержит идентификаторы для уведомления, без содержимого документа.
type Record struct {
	Seq       int64
	Type      string
	CellID    string
	SessionID *uuid.UUID
}

// Store читает зафиксированные записи PostgreSQL.
type Store struct{ pool *pgxpool.Pool }

// New подключает хранилище к пулу Workspace.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Position возвращает видимую зафиксированную позицию потока.
func (s *Store) Position(ctx context.Context, key Stream) (Bounds, error) {
	var bounds Bounds
	err := s.pool.QueryRow(ctx, `
        SELECT coalesce(head,0),coalesce(floor,0)
        FROM (SELECT 1) AS baseline LEFT JOIN workspace.notebook_event_streams
        ON kind=$1 AND stream_id=$2 AND notebook_id=$3`, key.Kind, key.ID, key.NotebookID).
		Scan(&bounds.Head, &bounds.Floor)
	return bounds, err
}

// Replay читает не более 64 записей после after. Граница истории читается в том же снимке.
func (s *Store) Replay(ctx context.Context, key Stream, after int64) ([]Record, error) {
	rows, err := s.pool.Query(ctx, `
        SELECT s.floor, s.head, e.seq, e.event_type, e.cell_id, e.session_id
        FROM (SELECT 1) AS baseline LEFT JOIN workspace.notebook_event_streams s
            ON s.kind=$1 AND s.stream_id=$2 AND s.notebook_id=$3
        LEFT JOIN LATERAL (
            SELECT seq,event_type,cell_id,session_id FROM workspace.notebook_events
            WHERE kind=$1 AND stream_id=$2 AND notebook_id=$3 AND seq>$4
            ORDER BY seq LIMIT 64
        ) e ON $4 BETWEEN coalesce(s.floor,0) AND coalesce(s.head,0)
        ORDER BY e.seq`, key.Kind, key.ID, key.NotebookID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []Record
	for rows.Next() {
		var floor, head, seq *int64
		var eventType, cellID *string
		var session *uuid.UUID
		if err = rows.Scan(&floor, &head, &seq, &eventType, &cellID, &session); err != nil {
			return nil, err
		}
		if after < 0 || floor != nil && after < *floor || head != nil && after > *head || head == nil && after != 0 {
			return nil, ErrHistory
		}
		if seq != nil {
			page = append(page, Record{*seq, *eventType, *cellID, session})
		}
	}
	return page, rows.Err()
}

// ErrHistory сообщает, что запрошенный префикс журнала больше недоступен.
var ErrHistory = errors.New("workspace event history unavailable")

const (
	pruneRowsPerTick    = 1024
	pruneBatchesPerTick = 64
)

// Prune удаляет устаревшие префиксы журналов с общим бюджетом на запуск.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) error {
	remaining := int64(pruneRowsPerTick)
	for range pruneBatchesPerTick {
		deleted, err := s.pruneStream(ctx, cutoff, remaining)
		if err != nil {
			return err
		}
		remaining -= deleted
		if deleted == 0 || remaining == 0 {
			return nil
		}
	}
	return nil
}

// pruneStream блокирует один журнал и обновляет его границу вместе с удалением.
func (s *Store) pruneStream(ctx context.Context, cutoff time.Time, limit int64) (int64, error) {
	result, err := s.pool.Exec(ctx, `
        WITH candidate AS MATERIALIZED (
            SELECT s.kind,s.stream_id,s.notebook_id,s.floor
            FROM workspace.notebook_events e JOIN workspace.notebook_event_streams s
                ON (e.kind,e.stream_id,e.notebook_id,e.seq)=(s.kind,s.stream_id,s.notebook_id,s.floor+1)
            WHERE e.recorded_at<$1 ORDER BY e.recorded_at LIMIT 1 FOR UPDATE OF s SKIP LOCKED
        ), prefix AS (
            SELECT e.seq,e.recorded_at FROM workspace.notebook_events e JOIN candidate c USING(kind,stream_id,notebook_id)
            WHERE e.seq>c.floor ORDER BY e.seq LIMIT $2
        ), boundary AS (
            SELECT min(seq) FILTER (WHERE recorded_at >= $1) AS keep_from FROM prefix
        ), advanced AS (
            UPDATE workspace.notebook_event_streams s
            SET floor=(SELECT max(seq) FROM prefix, boundary WHERE keep_from IS NULL OR seq<keep_from)
            FROM candidate c WHERE (s.kind,s.stream_id,s.notebook_id)=(c.kind,c.stream_id,c.notebook_id)
            RETURNING s.kind,s.stream_id,s.notebook_id,s.floor
        )
        DELETE FROM workspace.notebook_events e USING advanced a
        WHERE (e.kind,e.stream_id,e.notebook_id)=(a.kind,a.stream_id,a.notebook_id) AND e.seq<=a.floor`, cutoff, limit)
	return result.RowsAffected(), err
}

// OldestAgeSeconds возвращает возраст самой старой записи в секундах. Пустой журнал даёт 0.
func (s *Store) OldestAgeSeconds(ctx context.Context, now time.Time) (float64, error) {
	var age float64
	err := s.pool.QueryRow(ctx, `
        SELECT greatest(0,extract(epoch FROM $1::timestamptz-(
            SELECT recorded_at FROM workspace.notebook_events ORDER BY recorded_at LIMIT 1
        )))::float8`, now).Scan(&age)
	return age, err
}
