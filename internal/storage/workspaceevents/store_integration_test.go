package workspaceevents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceevents"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
)

func TestWorkspaceEventCommitOrder(t *testing.T) {
	pool := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	journal := workspaceevents.New(pool)
	ctx := t.Context()
	key := workspaceevents.Stream{Kind: workspaceevents.Documents, ID: 42}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SELECT workspace.append_notebook_event(1::smallint,42,0,'comments.changed','first')"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, appendErr := pool.Exec(ctx, "SELECT workspace.append_notebook_event(1::smallint,42,0,'comments.changed','second')")
		done <- appendErr
	}()
	select {
	case appendErr := <-done:
		t.Fatalf("second writer escaped before commit: %v", appendErr)
	case <-time.After(100 * time.Millisecond):
	}
	bounds, err := journal.Position(ctx, key)
	if err != nil || bounds.Head != 0 {
		t.Fatalf("uncommitted head: %+v, %v", bounds, err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	page, err := journal.Replay(ctx, key, 0)
	if err != nil || len(page) != 2 || page[0].CellID != "first" || page[1].CellID != "second" {
		t.Fatalf("replayed %+v, %v", page, err)
	}
	rolledBack, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rolledBack.Exec(ctx, "SELECT workspace.append_notebook_event(1::smallint,42,0,'comments.changed','rolled-back')"); err != nil {
		_ = rolledBack.Rollback(ctx)
		t.Fatal(err)
	}
	if err = rolledBack.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if page, err = journal.Replay(ctx, key, 2); err != nil || len(page) != 0 {
		t.Fatalf("rollback leaked %+v, %v", page, err)
	}
	if err = journal.Prune(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = journal.Replay(ctx, key, 0); !errors.Is(err, workspaceevents.ErrHistory) {
		t.Fatalf("expected expired history, got %v", err)
	}
	bounds, err = journal.Position(ctx, key)
	if err != nil || bounds.Head != 2 || bounds.Floor != 2 {
		t.Fatalf("pruned bounds %+v, %v", bounds, err)
	}
}
