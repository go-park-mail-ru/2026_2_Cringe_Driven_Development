// Package tools связывает инструменты MCP с операциями Workspace.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/spec/workspace/mcp"
	"github.com/google/uuid"
)

// Notebook предоставляет согласованное чтение и штатное редактирование.
type Notebook interface {
	List(context.Context, int64, notebooks.ListInput) (notebooks.ListPage, error)
	ReadableIdentity(context.Context, int64, int64) (string, bool, error)
	ReadableCellIndex(context.Context, int64, int64) (N.Content, error)
	ReadableCell(context.Context, int64, int64, string, int) (N.CellChange, int, error)
	EditCell(context.Context, int64, int64, string, string, string) (N.CellChange, error)
}

// Runtime предоставляет операции пользовательской очереди.
type Runtime interface {
	Start(context.Context, int64, int64, R.StartRequest) (R.Session, error)
	GetSession(context.Context, int64, uuid.UUID) (R.Session, error)
	GetExecution(context.Context, int64, uuid.UUID, string) (R.Execution, error)
	Execute(context.Context, int64, uuid.UUID, R.ExecuteRequest) (R.Execution, error)
	ExecuteNotebookBatch(context.Context, int64, uuid.UUID, R.NotebookBatchRequest) (R.Batch, error)
}

// Registry проверяет текущие права и вызывает операции Workspace.
type Registry struct {
	notebooks Notebook
	runtime   Runtime
	catalog   []entry
}

type target struct {
	userID, notebookID int64
}

type inputProperty struct {
	Type      string `json:"type"`
	MinLength int    `json:"minLength"`
	MaxLength int    `json:"maxLength"`
	Minimum   int    `json:"minimum"`
	Maximum   int    `json:"maximum"`
	Pattern   string `json:"pattern"`
	Format    string `json:"format"`
}

type inputSchema struct {
	Properties map[string]inputProperty `json:"properties"`
	Required   []string                 `json:"required"`
}

type entry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Input       json.RawMessage `json:"inputSchema"`
	Output      json.RawMessage `json:"outputSchema"`
	schema      inputSchema
	ownerOnly   bool
	invoke      func(context.Context, target, map[string]string) (any, error)
}

// NewRegistry связывает контракт инструментов с реализацией.
func NewRegistry(books Notebook, runtime Runtime) (*Registry, error) {
	r := &Registry{notebooks: books, runtime: runtime}
	var catalog struct {
		Tools []entry `json:"tools"`
	}
	if err := json.Unmarshal([]byte(mcpspec.ToolCatalog()), &catalog); err != nil {
		return nil, fmt.Errorf("decode MCP catalog: %w", err)
	}
	actions := map[string]struct {
		invoke    func(context.Context, target, map[string]string) (any, error)
		ownerOnly bool
	}{
		"list_notebooks":       {r.listNotebooks, false},
		"read_notebook":        {r.readNotebook, false},
		"read_cell":            {r.readCell, false},
		"edit_cell":            {r.editCell, true},
		"start_runtime":        {r.startRuntime, true},
		"get_runtime_status":   {r.runtimeStatus, true},
		"run_cell":             {r.runCell, true},
		"run_notebook":         {r.runNotebook, true},
		"get_execution_status": {r.executionStatus, true},
	}
	for i := range catalog.Tools {
		tool := &catalog.Tools[i]
		action, ok := actions[tool.Name]
		if !ok {
			return nil, fmt.Errorf("missing MCP implementation for %q", tool.Name)
		}
		if err := json.Unmarshal(tool.Input, &tool.schema); err != nil {
			return nil, fmt.Errorf("decode MCP input schema for %q: %w", tool.Name, err)
		}
		tool.invoke, tool.ownerOnly = action.invoke, action.ownerOnly
		delete(actions, tool.Name)
	}
	if len(actions) != 0 {
		return nil, errors.New("incomplete MCP catalog")
	}
	r.catalog = catalog.Tools
	return r, nil
}

// List выдаёт схемы каждого инструмента.
func (r *Registry) List() []mcp.Definition {
	out := make([]mcp.Definition, 0, len(r.catalog))
	for _, tool := range r.catalog {
		out = append(out, mcp.Definition{Name: tool.Name, Description: tool.Description, InputSchema: tool.Input, OutputSchema: tool.Output})
	}
	return out
}

// Call проверяет доступ по текущим правам и формирует оба представления результата.
func (r *Registry) Call(ctx context.Context, g oauth.Grant, name string, raw json.RawMessage) (mcp.Result, error) {
	for _, tool := range r.catalog {
		if tool.Name == name {
			return r.call(ctx, g.UserID, tool, raw)
		}
	}
	return mcp.Result{}, badArguments()
}

func (r *Registry) call(ctx context.Context, userID int64, tool entry, raw json.RawMessage) (mcp.Result, error) {
	args, err := arguments(tool.schema, raw)
	if err != nil {
		return mcp.Result{}, err
	}
	t := target{userID: userID}
	if tool.Name != "list_notebooks" {
		t.notebookID, err = strconv.ParseInt(args["notebook_id"], 10, 64)
		if err != nil || t.notebookID <= 0 {
			return mcp.Result{}, badArguments()
		}
		_, owner, lookupErr := r.notebooks.ReadableIdentity(ctx, t.notebookID, userID)
		if lookupErr != nil {
			return mcp.Result{}, operationError(lookupErr)
		}
		if tool.ownerOnly && !owner {
			return mcp.Result{}, denied()
		}
	}
	value, err := tool.invoke(ctx, t, args)
	if err != nil {
		return mcp.Result{}, operationError(err)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return mcp.Result{}, err
	}
	return mcp.Result{StructuredContent: json.RawMessage(encoded), Content: []mcp.Text{{Type: "text", Text: string(encoded)}}}, nil
}

func arguments(schema inputSchema, raw json.RawMessage) (map[string]string, error) {
	values := map[string]json.RawMessage{}
	raw = bytes.TrimSpace(raw)
	if len(raw) != 0 && (raw[0] != '{' || json.Unmarshal(raw, &values) != nil) {
		return nil, badArguments()
	}
	for _, key := range schema.Required {
		if _, ok := values[key]; !ok {
			return nil, badArguments()
		}
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		property, ok := schema.Properties[key]
		if !ok {
			return nil, badArguments()
		}
		parsed, ok := property.parse(value)
		if !ok {
			return nil, badArguments()
		}
		out[key] = parsed
	}
	return out, nil
}

func (p inputProperty) parse(raw json.RawMessage) (string, bool) {
	switch p.Type {
	case "integer":
		n, err := strconv.Atoi(string(raw))
		return string(raw), err == nil && n >= p.Minimum && n <= p.Maximum
	case "string":
		var value string
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
			return "", false
		}
		if len(value) < p.MinLength || p.MaxLength > 0 && len(value) > p.MaxLength {
			return "", false
		}
		if p.Pattern != "" {
			ok, err := regexp.MatchString(p.Pattern, value)
			return value, err == nil && ok
		}
		if p.Format == "uuid" {
			id, err := uuid.Parse(value)
			return value, err == nil && id != uuid.Nil && len(value) == 36
		}
		return value, true
	default:
		return "", false
	}
}

func badArguments() mcp.OperationError {
	return mcp.OperationError{Code: "invalid_arguments", Message: "Invalid tool arguments"}
}
func denied() mcp.OperationError {
	return mcp.OperationError{Code: "permission_denied", Message: "Operation is outside the granted permissions"}
}
func notFound() mcp.OperationError {
	return mcp.OperationError{Code: "not_found", Message: "Notebook, cell or runtime was not found"}
}

func operationError(err error) error {
	switch {
	case errors.Is(err, oauth.ErrNotFound), errors.Is(err, notebooks.ErrNotebookNotFound), errors.Is(err, notebooks.ErrCellNotFound), errors.Is(err, R.ErrNotFound):
		return notFound()
	case errors.Is(err, notebooks.ErrInvalidList), errors.Is(err, notebooks.ErrInvalidHash), errors.Is(err, notebooks.ErrTooLarge), errors.Is(err, R.ErrInvalid):
		return badArguments()
	case errors.Is(err, notebooks.ErrNotebookConflict), errors.Is(err, R.ErrRevisionConflict):
		return mcp.OperationError{Code: "revision_conflict", Message: "The notebook revision has changed"}
	case errors.Is(err, R.ErrSourceConflict):
		return mcp.OperationError{Code: "source_conflict", Message: "The saved cell source has changed"}
	case errors.Is(err, R.ErrIdempotencyConflict):
		return mcp.OperationError{Code: "idempotency_conflict", Message: "The request key was already used with different parameters"}
	case errors.Is(err, R.ErrRunAllDisabled):
		return mcp.OperationError{Code: "run_all_disabled", Message: "Run All is disabled"}
	case errors.Is(err, R.ErrNoCodeCells):
		return mcp.OperationError{Code: "no_code_cells", Message: "The notebook contains no code cells"}
	case errors.Is(err, R.ErrQueueFull):
		return mcp.OperationError{Code: "queue_full", Message: "The runtime queue is full"}
	case errors.Is(err, R.ErrQuotaExhausted):
		return mcp.OperationError{Code: "quota_exhausted", Message: "The runtime quota is exhausted"}
	case errors.Is(err, R.ErrRuntimeNotReady), errors.Is(err, R.ErrConflict), errors.Is(err, R.ErrActiveSessionExists):
		return mcp.OperationError{Code: "runtime_not_ready", Message: "The notebook runtime is not ready for this operation"}
	default:
		return err
	}
}
