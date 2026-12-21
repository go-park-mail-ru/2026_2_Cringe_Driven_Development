package postgres

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

// TestReadableCellProjection проверяет изоляцию и предел чтения больших сохранённых результатов.
func TestReadableCellProjection(t *testing.T) {
	repo, pool := testRepository(t)
	ctx := t.Context()
	count := int64(4)
	book, createErr := repo.Create(ctx, domain.Notebook{OwnerID: 1, Name: "Projection", Document: domain.Document{NBFormat: 4, NBFormatMinor: 5}, Cells: []domain.Cell{
		{ID: "notes", Kind: domain.CellKindMarkdown, Source: "notes"},
		{ID: "answer", Kind: domain.CellKindCode, Source: "print(42)", Outputs: json.RawMessage(`[{"text":"42"}]`),
			ExecutionCount: &count, HasExecutionCount: true, HasRuntimeMetadata: true},
		{ID: "large", Kind: domain.CellKindCode, Source: "print('large')", Outputs: json.RawMessage(`[{"text":"` + strings.Repeat("x", 256<<10) + `"}]`),
			HasExecutionCount: true, HasRuntimeMetadata: true},
	}})
	if createErr != nil {
		t.Fatal(createErr)
	}
	for _, reader := range []int{2, 3} {
		if _, err := pool.Exec(ctx, "INSERT INTO identity.users(id,login,password_hash) OVERRIDING SYSTEM VALUE VALUES($1,$2,'hash')", reader, "reader-"+string(rune('0'+reader))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO workspace.notebook_readers(notebook_id,user_id,role) VALUES($1,2,'viewer')", book.ID); err != nil {
		t.Fatal(err)
	}
	index, err := repo.ReadableCellIndex(ctx, book.ID, 2)
	if err != nil || len(index.Cells) != 3 || index.Cells[0].ID != "notes" || index.Cells[1].ID != "answer" || index.Cells[2].Source != "" {
		t.Fatalf("unexpected cell index: %v, %v", index, err)
	}
	answer, position, err := repo.ReadableCell(ctx, book.ID, 2, "answer", 192<<10)
	if err != nil || position != 1 || answer.Hash != index.Hash || answer.Cell.Source != "print(42)" ||
		answer.Cell.ExecutionCount == nil || *answer.Cell.ExecutionCount != 4 || !strings.Contains(string(answer.Cell.Outputs), "42") {
		t.Fatalf("unexpected answer projection: %v, position %d, error %v", answer, position, err)
	}
	large, _, err := repo.ReadableCell(ctx, book.ID, 2, "large", 192<<10)
	if err != nil || !large.Cell.OutputTruncated || string(large.Cell.Outputs) != "[]" {
		t.Fatalf("large output was not bounded: %d bytes, truncated=%t, %v", len(large.Cell.Outputs), large.Cell.OutputTruncated, err)
	}
	if _, _, err := repo.ReadableCell(ctx, book.ID, 3, "answer", 192<<10); !errors.Is(err, usecase.ErrCellNotFound) {
		t.Fatalf("foreign notebook read: %v", err)
	}
}
