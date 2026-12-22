package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
)

type fixtureNotebook struct {
	cell  N.Cell
	edits int
}

func (n *fixtureNotebook) ReadableIdentity(_ context.Context, id, user int64) (string, bool, error) {
	if user == 9 || id > 3 {
		return "", false, oauth.ErrNotFound
	}
	return "fixture", user == 1, nil
}

func (n *fixtureNotebook) List(_ context.Context, _ int64, _ notebooks.ListInput) (notebooks.ListPage, error) {
	return notebooks.ListPage{Items: []N.NotebookSummary{{ID: 2, Name: "fixture", Role: "viewer"}}}, nil
}

func (n *fixtureNotebook) ReadableCellIndex(context.Context, int64, int64) (N.Content, error) {
	return N.Content{Hash: "saved", Cells: []N.Cell{n.cell}}, nil
}

func (n *fixtureNotebook) ReadableCell(_ context.Context, _, _ int64, id string, limit int) (N.CellChange, int, error) {
	cell := n.cell
	if cell.ID != id {
		return N.CellChange{}, 0, oauth.ErrNotFound
	}
	if len(cell.Outputs) > limit {
		cell.Outputs = nil
		cell.OutputTruncated = true
	}
	return N.CellChange{Hash: "saved", Cell: cell}, 0, nil
}

func (n *fixtureNotebook) EditCell(_ context.Context, _, _ int64, _, _, source string) (N.CellChange, error) {
	n.edits++
	return N.CellChange{Hash: "edited", Cell: N.Cell{Source: source}}, nil
}

type fixtureRuntime struct{ Runtime }

func (fixtureRuntime) GetSession(_ context.Context, _ int64, id uuid.UUID) (R.Session, error) {
	return R.Session{ID: id, NotebookID: 3}, nil
}

// TestReadWithoutRuntimeAndCurrentPermissions проверяет сохранённый вывод и текущие права.
func TestReadWithoutRuntimeAndCurrentPermissions(t *testing.T) {
	count := int64(1)
	n := &fixtureNotebook{cell: N.Cell{ID: "a", Kind: N.CellKindCode, Source: "print(42)", ExecutionCount: &count,
		Outputs: json.RawMessage(`[{"output_type":"stream","name":"stdout","text":"42"}]`)}}
	r, err := NewRegistry(n, fixtureRuntime{})
	if err != nil {
		t.Fatal(err)
	}
	read := oauth.Grant{UserID: 2}
	result, err := r.Call(t.Context(), read, "read_cell", json.RawMessage(`{"notebook_id":"2","cell_id":"a"}`))
	if err != nil || len(result.Content) != 1 || !strings.Contains(result.Content[0].Text, `"text":"42"`) {
		t.Fatalf("read fixture: %+v, %v", result, err)
	}
	for _, tc := range []struct {
		g                oauth.Grant
		tool, args, code string
	}{
		{read, "edit_cell", `{"notebook_id":"2","cell_id":"a","expected_revision":"saved","source":"!"}`, "permission_denied"},
		{read, "edit_cell", `{"notebook_id":"3","cell_id":"a","expected_revision":"saved","source":"!"}`, "permission_denied"},
		{read, "start_runtime", `{"notebook_id":"2","request_id":"r"}`, "permission_denied"},
		{oauth.Grant{UserID: 9}, "read_cell", `{"notebook_id":"2","cell_id":"a"}`, "not_found"},
		{oauth.Grant{UserID: 1}, "run_cell", `{"notebook_id":"2","session_id":"38340fb7-7e11-4cf5-b8e8-1de8f88976fa","execution_id":"r","cell_id":"a","source_hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`, "not_found"},
	} {
		_, err := r.Call(t.Context(), tc.g, tc.tool, json.RawMessage(tc.args))
		var failure mcp.OperationError
		if !errors.As(err, &failure) || failure.Code != tc.code {
			t.Fatalf("%s: %v, want %s", tc.tool, err, tc.code)
		}
	}
	if n.edits != 0 {
		t.Fatal("unauthorized edit reached Workspace")
	}
}

// TestNotebookContentLimits keeps the complete hash and valid UTF-8 after truncation.
func TestNotebookContentLimits(t *testing.T) {
	source := strings.Repeat("ё\x01", 30000)
	n := &fixtureNotebook{cell: N.Cell{ID: "a", Kind: N.CellKindCode, Source: source,
		Outputs: json.RawMessage(`[{"output_type":"stream","name":"stdout","text":"` + strings.Repeat("x", 300000) + `"}]`)}}
	r, err := NewRegistry(n, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.Call(t.Context(), oauth.Grant{UserID: 1}, "read_cell", json.RawMessage(`{"notebook_id":"2","cell_id":"a"}`))
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Source          string `json:"source"`
		Hash            string `json:"source_hash"`
		SourceTruncated bool   `json:"source_truncated"`
		OutputTruncated bool   `json:"output_truncated"`
	}
	if decodeErr := json.Unmarshal([]byte(result.Content[0].Text), &data); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if data.Hash != sourceHash(source) || !data.SourceTruncated || !data.OutputTruncated || !strings.HasPrefix(source, data.Source) {
		t.Fatal("truncation lost source integrity")
	}
	packed, err := json.Marshal(result)
	if err != nil || len(packed) >= mcp.ResponseLimit {
		t.Fatalf("oversized result: %d bytes, %v", len(packed), err)
	}
	if len(r.List()) != 9 {
		t.Fatal("incomplete tool catalog")
	}
}
