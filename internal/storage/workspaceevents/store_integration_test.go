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

func TestPruneMultipleStreams(t *testing.T) {
	pool := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	ctx := t.Context()
	journal := workspaceevents.New(pool)
	now := time.Now().Truncate(time.Second)
	cutoff := now.Add(-24 * time.Hour)
	_, err := pool.Exec(ctx, `
		SELECT workspace.append_notebook_event(1::smallint,id,0,'comments.changed','old')
		FROM generate_series(1,70) AS id
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE workspace.notebook_events SET recorded_at=$1", now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "SELECT workspace.append_notebook_event(1::smallint,1,0,'comments.changed','fresh')"); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE workspace.notebook_events SET recorded_at=$1 WHERE cell_id='fresh'", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	age, err := journal.OldestAgeSeconds(ctx, now)
	if err != nil || age != (25*time.Hour).Seconds() {
		t.Fatalf("oldest age = %v before cleanup: %v", age, err)
	}
	if err = journal.Prune(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	var pruned int
	if err = pool.QueryRow(ctx, "SELECT count(*) FROM workspace.notebook_event_streams WHERE floor=1").Scan(&pruned); err != nil || pruned != 64 {
		t.Fatalf("pruned streams = %d, want 64: %v", pruned, err)
	}
	if err = journal.Prune(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	key := workspaceevents.Stream{Kind: workspaceevents.Documents, ID: 1}
	page, err := journal.Replay(ctx, key, 1)
	if err != nil || len(page) != 1 || page[0].CellID != "fresh" {
		t.Fatalf("fresh history = %+v: %v", page, err)
	}
	if _, err = journal.Replay(ctx, key, 0); !errors.Is(err, workspaceevents.ErrHistory) {
		t.Fatalf("expected expired history: %v", err)
	}
	age, err = journal.OldestAgeSeconds(ctx, now)
	if err != nil || age != time.Hour.Seconds() {
		t.Fatalf("oldest age = %v after cleanup: %v", age, err)
	}
}

func TestPruneHonorsRowBudgetAndPreservesCurrentPrefix(t *testing.T) {
	pool := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	ctx := t.Context()
	journal := workspaceevents.New(pool)
	now := time.Now().Truncate(time.Second)
	cutoff := now.Add(-24 * time.Hour)
	_, err := pool.Exec(ctx, `
		SELECT workspace.append_notebook_event(1::smallint,id,0,'comments.changed','old')
		FROM generate_series(1,2) AS id CROSS JOIN generate_series(1,600)
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE workspace.notebook_events SET recorded_at=$1", now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = journal.Prune(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	var pruned int
	if err = pool.QueryRow(ctx, "SELECT sum(floor) FROM workspace.notebook_event_streams").Scan(&pruned); err != nil || pruned != 1024 {
		t.Fatalf("deleted records = %d, want 1024: %v", pruned, err)
	}
	if _, err = pool.Exec(ctx, `
		SELECT workspace.append_notebook_event(1::smallint,3,0,'comments.changed','mixed')
		FROM generate_series(1,3)
	`); err != nil {
		t.Fatal(err)
	}
	// Время могло пойти назад. Старая запись после свежей не позволяет перескочить через свежую.
	if _, err = pool.Exec(ctx, "UPDATE workspace.notebook_events SET recorded_at=$1 WHERE stream_id=3 AND seq IN (1,3)", now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = journal.Prune(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	page, err := journal.Replay(ctx, workspaceevents.Stream{Kind: workspaceevents.Documents, ID: 3}, 1)
	if err != nil || len(page) != 2 || page[0].Seq != 2 || page[1].Seq != 3 {
		t.Fatalf("history after skipping a newer timestamp = %+v: %v", page, err)
	}
}
