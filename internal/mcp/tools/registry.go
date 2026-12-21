// Package tools связывает инструменты MCP с операциями Workspace.
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	"github.com/google/uuid"
)

// Notebook предоставляет согласованное чтение и штатное редактирование.
type Notebook interface {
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

// Registry проверяет область выдачи и вызывает операции Workspace.
type Registry struct {
	notebooks Notebook
	lookup    oauth.LookupNotebook
	runtime   Runtime
	catalog   []entry
}

type entry struct {
	inputs properties
	mcp.Definition
	scope  oauth.Scope
	invoke func(context.Context, oauth.Grant, map[string]string) (any, error)
}

// NewRegistry объявляет каталог встроенных инструментов блокнота.
func NewRegistry(books Notebook, lookup oauth.LookupNotebook, runtime Runtime) *Registry {
	r := &Registry{notebooks: books, lookup: lookup, runtime: runtime}
	r.catalog = []entry{
		define("read_notebook", "Read the saved notebook revision and ordered cells", oauth.Read, nil, fields("revision"), objectArray("cells", fields("cell_id", "type")), r.readNotebook),
		define("read_cell", "Read a saved cell and its last saved output", oauth.Read, []string{"cell_id"}, fields("revision", "cell_id", "type", "source", "source_hash"),
			properties{"position": scalar("integer"), "outputs": outputArray(), "execution_count": optionalCount(), "source_truncated": scalar("boolean"), "output_truncated": scalar("boolean")}, r.readCell),
		define("edit_cell", "Replace a saved cell source if the notebook revision matches", oauth.Edit, []string{"cell_id", "expected_revision", "source"}, fields("revision", "source_hash"), nil, r.editCell),
		define("start_runtime", "Start the Python runtime for the granted notebook", oauth.Run, []string{"request_id"}, fields("session_id", "status"), nil, r.startRuntime),
		define("get_runtime_status", "Read the status of the notebook runtime", oauth.Run, []string{"session_id"}, fields("session_id", "status"), properties{"reason": scalar("string")}, r.runtimeStatus),
		define("run_cell", "Queue a saved code cell if the source hash matches", oauth.Run, []string{"session_id", "execution_id", "cell_id", "source_hash"}, fields("session_id", "execution_id"), nil, r.runCell),
		define("run_notebook", "Queue all saved code cells at a fixed notebook revision", oauth.Run, []string{"session_id", "request_id", "expected_revision"}, fields("session_id", "request_id"), properties{"execution_ids": map[string]any{"type": "array", "items": scalar("string")}}, r.runNotebook),
		define("get_execution_status", "Read the status and output of a specific execution", oauth.Run, []string{"session_id", "execution_id"}, fields("session_id", "execution_id", "status"),
			properties{"outputs": outputArray(), "execution_count": optionalCount(), "output_truncated": scalar("boolean")}, r.executionStatus),
	}
	return r
}

type properties map[string]any

func scalar(kind string) map[string]any { return map[string]any{"type": kind} }

func outputArray() map[string]any {
	return map[string]any{"type": "array", "items": scalar("object")}
}

func optionalCount() map[string]any {
	return map[string]any{"type": []string{"integer", "null"}}
}

func fields(names ...string) properties {
	result := make(properties, len(names))
	for _, name := range names {
		result[name] = scalar("string")
	}
	return result
}

func objectArray(name string, item properties) properties {
	return properties{name: map[string]any{"type": "array", "items": schema(item, []string{"cell_id", "type"})}}
}

func schema(p properties, required []string) map[string]any {
	s := map[string]any{"type": "object", "properties": p, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func define(name, description string, scope oauth.Scope, input []string, output, extra properties,
	invoke func(context.Context, oauth.Grant, map[string]string) (any, error)) entry {
	in := fields(input...)
	for _, field := range input {
		if field == "source" {
			in[field] = map[string]any{"type": "string", "maxLength": N.MaxSourceBytes}
		} else {
			in[field] = map[string]any{"type": "string", "minLength": 1, "maxLength": 128}
		}
	}
	for name, prop := range extra {
		output[name] = prop
	}
	required := make([]string, 0, len(output))
	for name := range output {
		if name != "reason" {
			required = append(required, name)
		}
	}
	sort.Strings(required)
	return entry{Definition: mcp.Definition{Name: name, Description: description, InputSchema: schema(in, input),
		OutputSchema: map[string]any{"type": "object", "oneOf": []any{schema(output, required), schema(fields("code", "message"), []string{"code", "message"})}}}, scope: scope, inputs: in, invoke: invoke}
}

// List выдаёт схемы каждого инструмента.
func (r *Registry) List() []mcp.Definition {
	out := make([]mcp.Definition, 0, len(r.catalog))
	for _, tool := range r.catalog {
		out = append(out, tool.Definition)
	}
	return out
}

// Call проверяет доступ по текущим правам и формирует оба представления результата.
func (r *Registry) Call(ctx context.Context, g oauth.Grant, name string, raw json.RawMessage) (mcp.Result, error) {
	for _, tool := range r.catalog {
		if tool.Name != name {
			continue
		}
		if g.Scope&tool.scope == 0 {
			return mcp.Result{}, denied()
		}
		_, owner, err := r.lookup(ctx, g.NotebookID, g.UserID)
		if err != nil {
			return mcp.Result{}, operationError(err)
		}
		if tool.scope != oauth.Read && !owner {
			return mcp.Result{}, denied()
		}
		args, err := arguments(tool.inputs, raw)
		if err != nil {
			return mcp.Result{}, err
		}
		value, err := tool.invoke(ctx, g, args)
		if err != nil {
			return mcp.Result{}, operationError(err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return mcp.Result{}, err
		}
		return mcp.Result{StructuredContent: json.RawMessage(encoded), Content: []mcp.Text{{Type: "text", Text: string(encoded)}}}, nil
	}
	return mcp.Result{}, badArguments()
}

func arguments(p properties, raw json.RawMessage) (map[string]string, error) {
	values := map[string]json.RawMessage{}
	raw = bytes.TrimSpace(raw)
	if len(raw) != 0 && (raw[0] != '{' || json.Unmarshal(raw, &values) != nil) || len(values) != len(p) {
		return nil, badArguments()
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		var parsed string
		if _, ok := p[key]; !ok || len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &parsed) != nil {
			return nil, badArguments()
		}
		if key == "source" && len(parsed) > N.MaxSourceBytes || key != "source" && (parsed == "" || len(parsed) > 128) {
			return nil, badArguments()
		}
		out[key] = parsed
	}
	return out, nil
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
	case errors.Is(err, notebooks.ErrInvalidHash), errors.Is(err, notebooks.ErrTooLarge), errors.Is(err, R.ErrInvalid):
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
