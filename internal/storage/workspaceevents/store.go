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

// Prune удаляет один ограниченный префикс журнала старше cutoff.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) error {
	_, err := s.pool.Exec(ctx, `
        WITH candidate AS MATERIALIZED (
            SELECT kind,stream_id,notebook_id FROM workspace.notebook_events
            WHERE recorded_at<$1 ORDER BY recorded_at LIMIT 1
        ), prefix AS (
            SELECT e.seq FROM workspace.notebook_events e JOIN candidate c USING(kind,stream_id,notebook_id)
            WHERE e.recorded_at<$1 ORDER BY e.seq LIMIT 1024
        ), advanced AS (
            UPDATE workspace.notebook_event_streams s
            SET floor=greatest(s.floor,(SELECT max(seq) FROM prefix))
            FROM candidate c WHERE (s.kind,s.stream_id,s.notebook_id)=(c.kind,c.stream_id,c.notebook_id)
            RETURNING s.kind,s.stream_id,s.notebook_id,s.floor
        )
        DELETE FROM workspace.notebook_events e USING advanced a
        WHERE (e.kind,e.stream_id,e.notebook_id)=(a.kind,a.stream_id,a.notebook_id) AND e.seq<=a.floor`, cutoff)
	return err
}
