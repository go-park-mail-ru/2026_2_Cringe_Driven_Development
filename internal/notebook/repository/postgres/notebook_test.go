package postgres

import (
	"context"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestModifyFinalizesAfterRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tx := &finalizationTx{}
	repo := NewNotebookRepository(finalizationDB{tx: tx})
	err := repo.Modify(ctx, 1, 1, func(models.Notebook) (int, error) {
		// В этот момент запись в S3 уже подтверждена.
		cancel()
		return 2, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !tx.updated || !tx.committed {
		t.Fatal("metadata must be committed after a successful file write")
	}
}

type finalizationDB struct {
	DB
	tx pgx.Tx
}

//nolint:ireturn // Сигнатура порта DB.
func (db finalizationDB) Begin(context.Context) (pgx.Tx, error) { return db.tx, nil }

type finalizationTx struct {
	pgx.Tx
	updated   bool
	committed bool
}

//nolint:ireturn // Сигнатура интерфейса pgx.Tx.
func (*finalizationTx) QueryRow(context.Context, string, ...any) pgx.Row { return notebookRow{} }

func (tx *finalizationTx) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	tx.updated = ctx.Err() == nil
	return pgconn.CommandTag{}, ctx.Err()
}

func (tx *finalizationTx) Commit(ctx context.Context) error {
	tx.committed = ctx.Err() == nil
	return ctx.Err()
}

func (*finalizationTx) Rollback(context.Context) error { return nil }

type notebookRow struct{}

func (notebookRow) Scan(...any) error { return nil }
