package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	notebook "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceguard"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Queue читает только незавершённые исполнения ячеек: выполняемое первым, затем ожидающие; инспекции не
// включаются.
func (s *Store) Queue(ctx context.Context, owner int64, sid uuid.UUID) (D.Queue, error) {
	q := D.Queue{SessionID: sid, Items: []D.QueueItem{}}
	if _, err := s.Owned(ctx, owner, sid); err != nil {
		return q, err
	}
	rows, err := s.db.Query(ctx, `SELECT id,cell_id,CASE WHEN data->'Public'->>'state'='RUNNING' THEN 'RUNNING' ELSE 'QUEUED' END
 FROM workspace.runtime_executions WHERE session_id=$1 AND cell_id!=''
 AND data->'Public'->>'state' NOT IN ('SUCCEEDED','FAILED','INTERRUPTED','TIMED_OUT','CANCELLED','UNKNOWN','REJECTED')
 ORDER BY (data->'Public'->>'state'='RUNNING') DESC,admission_order`, sid)
	if err != nil {
		return q, err
	}
	defer rows.Close()
	for rows.Next() {
		var item D.QueueItem
		if err = rows.Scan(&item.ExecutionID, &item.CellID, &item.State); err != nil {
			return q, err
		}
		q.Items = append(q.Items, item)
	}
	if err = rows.Err(); err != nil {
		return q, err
	}
	return q, nil
}

// AdmitBatch атомарно проверяет и сохраняет весь фиксированный пакет ячеек; повтор request_id возвращает
// прежние IDs.
func (s *Store) AdmitBatch(ctx context.Context, owner int64, sid uuid.UUID, r D.BatchRequest) (D.Batch, error) {
	out := D.Batch{SessionID: sid, RequestID: r.RequestID, ExecutionIDs: []string{}}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if r.ExpectedRevision == "" {
		if err = s.checkAdmission(ctx, tx, owner, sid); err != nil {
			return out, err
		}
	} else if _, err = workspaceguard.Actor(ctx, tx, owner); err != nil {
		return out, err
	}
	var nb int64
	var revision string
	err = tx.QueryRow(ctx, "SELECT n.id,n.revision FROM workspace.notebooks n JOIN workspace.runtime_sessions s ON s.notebook_id=n.id WHERE s.id=$1 AND s.owner_id=$2 AND n.owner_id=$2 FOR UPDATE OF n", sid, owner).Scan(&nb, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, D.ErrNotFound
	}
	if err != nil {
		return out, err
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	var priorRequest, priorResult []byte
	err = tx.QueryRow(ctx, "SELECT request,result FROM workspace.runtime_batches WHERE session_id=$1 AND request_id=$2", sid, r.RequestID).Scan(&priorRequest, &priorResult)
	if err == nil {
		var prior D.BatchRequest
		if err = json.Unmarshal(priorRequest, &prior); err != nil {
			return out, err
		}
		priorJSON, _ := json.Marshal(prior)
		if string(priorJSON) != string(payload) {
			return out, D.ErrIdempotencyConflict
		}
		if err = json.Unmarshal(priorResult, &out); err != nil {
			return out, err
		}
		return out, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if r.ExpectedRevision != "" {
		if r.NewRunError != nil {
			return out, r.NewRunError
		}
		if r.ExpectedRevision != revision {
			return out, D.ErrRevisionConflict
		}
		r.Cells, err = notebookBatchCells(ctx, tx, nb)
		if err != nil {
			return out, err
		}
		if len(r.Cells) == 0 {
			return out, D.ErrNoCodeCells
		}
	}
	v, err := readSession(tx.QueryRow(ctx, "SELECT data FROM workspace.runtime_sessions WHERE id=$1 FOR UPDATE", sid))
	if err != nil {
		return out, err
	}
	if v.State != D.Ready || v.StopOperation != "" {
		return out, D.ErrRuntimeNotReady
	}
	if r.ExpectedRevision != "" {
		if err = checkExecutionQuota(ctx, tx, v); err != nil {
			return out, err
		}
	}
	var count int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM workspace.runtime_executions WHERE session_id=$1 AND data->'Public'->>'state' NOT IN ('SUCCEEDED','FAILED','INTERRUPTED','TIMED_OUT','CANCELLED','UNKNOWN','REJECTED')`, sid).Scan(&count)
	if err != nil {
		return out, err
	}
	if count+len(r.Cells) > D.MaxQueuedCommands {
		return out, D.ErrQueueFull
	}
	previous := -1
	correlation := newExecutionCorrelation(ctx)
	for _, c := range r.Cells {
		code, sourceVersion, position, readErr := readCell(ctx, tx, nb, c.CellID)
		if readErr != nil {
			return out, readErr
		}
		if position <= previous {
			return out, D.ErrConflict
		}
		previous = position
		if len(code) > notebook.MaxSourceBytes {
			return out, D.ErrInvalid
		}
		hash := sha256.Sum256([]byte(code))
		if hex.EncodeToString(hash[:]) != c.SourceHash {
			return out, D.ErrSourceConflict
		}
		id := uuid.NewString()
		var attempt int64
		err = tx.QueryRow(ctx, "SELECT COALESCE(MAX(attempt),0)+1 FROM workspace.runtime_executions WHERE notebook_id=$1 AND cell_id=$2", nb, c.CellID).Scan(&attempt)
		if err != nil {
			return out, err
		}
		x := D.Execution{CorrelationID: correlation, SessionID: sid, ID: id, OwnerID: owner, NotebookID: nb, CellID: c.CellID, SourceHash: c.SourceHash, SourceVersion: sourceVersion, Code: code, TimeoutSeconds: r.TimeoutSeconds, Attempt: attempt, Dispatch: "PENDING", State: "PENDING", Outputs: []json.RawMessage{}, Projection: "pending"}
		if _, err = D.CommandPayload(D.Command{ExecutionID: id, Code: code, TimeoutSeconds: r.TimeoutSeconds}); err != nil {
			return out, err
		}
		data, encodeErr := encodeExecution(x)
		if encodeErr != nil {
			return out, encodeErr
		}
		if _, err = tx.Exec(ctx, "INSERT INTO workspace.runtime_executions(session_id,id,notebook_id,cell_id,attempt,data) VALUES($1,$2,$3,$4,$5,$6)", sid, id, nb, c.CellID, attempt, data); err != nil {
			return out, translate(err)
		}
		out.ExecutionIDs = append(out.ExecutionIDs, id)
	}
	result, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO workspace.runtime_batches(session_id,request_id,request,result) VALUES($1,$2,$3,$4)", sid, r.RequestID, payload, result); err != nil {
		return out, translate(err)
	}
	v.LastActivityAt = time.Now().UTC()
	v.ActivityPending = true
	raw, err := encodeSession(v)
	if err != nil {
		return out, err
	}
	_, err = tx.Exec(ctx, "UPDATE workspace.runtime_sessions SET data=$2,next_check=now(),lease_version=lease_version+1,lease_until='-infinity' WHERE id=$1", sid, raw)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// notebookBatchCells читает все code-ячейки под блокировкой строки блокнота.
func notebookBatchCells(ctx context.Context, tx pgx.Tx, notebookID int64) ([]D.BatchCell, error) {
	rows, err := tx.Query(ctx, `SELECT cell_id,source FROM workspace.notebook_cells
WHERE notebook_id=$1 AND kind='code' ORDER BY position`, notebookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cells []D.BatchCell
	for rows.Next() {
		var id, source string
		if err := rows.Scan(&id, &source); err != nil {
			return nil, err
		}
		hash := sha256.Sum256([]byte(source))
		cells = append(cells, D.BatchCell{CellID: id, SourceHash: hex.EncodeToString(hash[:])})
	}
	return cells, rows.Err()
}
