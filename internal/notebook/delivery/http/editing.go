package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
)

// GetNotebookContent возвращает содержимое блокнота из запроса r авторизованного владельца в ctx.
func (h *Handler) GetNotebookContent(ctx context.Context, req api.GetNotebookContentRequestObject) (api.GetNotebookContentResponseObject, error) {
	result, err := h.uc.Content(ctx, req.Id, userID(ctx))
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.GetNotebookContent404JSONResponse{Code: api.NotebookEditingErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := toAPIContent(result)
	if err != nil {
		return nil, err
	}
	return api.GetNotebookContent200JSONResponse{Body: body, Headers: api.GetNotebookContent200ResponseHeaders{ETag: quotedETag(result.Hash), CacheControl: noStore()}}, nil
}

// toAPIContent сохраняет вывод и состояние исполнения в снимке ячеек.
func toAPIContent(result domain.Content) (api.NotebookContent, error) {
	cells := make([]api.NotebookContent_Cells_Item, 0, len(result.Cells))
	for _, cell := range result.Cells {
		var item api.NotebookContent_Cells_Item
		if cell.Kind == domain.CellKindCode {
			outputs := []map[string]interface{}{}
			if len(cell.Outputs) > 0 {
				decoder := json.NewDecoder(bytes.NewReader(cell.Outputs))
				decoder.UseNumber()
				if err := decoder.Decode(&outputs); err != nil {
					return api.NotebookContent{}, err
				}
			}
			if outputs == nil {
				outputs = []map[string]interface{}{}
			}
			if err := item.FromNotebookContentCells1(api.NotebookContentCells1{Id: cell.ID, Kind: api.NotebookContentCells1Kind(cell.Kind), Source: cell.Source, Outputs: outputs, ExecutionCount: cell.ExecutionCount, OutputTruncated: cell.OutputTruncated}); err != nil {
				return api.NotebookContent{}, err
			}
		} else {
			if err := item.FromNotebookContentCells0(api.NotebookContentCells0{Id: cell.ID, Kind: api.NotebookContentCells0Kind(cell.Kind), Source: cell.Source}); err != nil {
				return api.NotebookContent{}, err
			}
		}
		cells = append(cells, item)
	}
	return api.NotebookContent{Hash: result.Hash, Cells: cells}, nil
}

// parseIfMatch принимает только один непустой сильный ETag; списки и wildcard
// не позволяют обходить проверку редакции блокнота.
func parseIfMatch(value string) (string, error) {
	if len(value) < 3 || value[0] != '"' || value[len(value)-1] != '"' {
		return "", errors.New("If-Match must contain one strong ETag")
	}
	hash := value[1 : len(value)-1]
	if strings.ContainsAny(hash, "\" \t\r\n") {
		return "", errors.New("If-Match must contain one strong ETag")
	}
	for _, c := range []byte(hash) {
		if c < 0x21 || c == 0x7f {
			return "", errors.New("invalid If-Match")
		}
	}
	return hash, nil
}

// quotedETag оформляет редакцию как HTTP entity tag.
func quotedETag(hash string) *string { value := `"` + hash + `"`; return &value }

// editingError преобразует прикладную ошибку редактирования в ответ API.
func editingError(err error) (int, api.NotebookEditingError) {
	code := api.NotebookEditingErrorCodeValidationError
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, usecase.ErrNotebookConflict):
		status = http.StatusConflict
		code = api.NotebookEditingErrorCodeNotebookConflict
	case errors.Is(err, usecase.ErrNotebookNotFound), errors.Is(err, usecase.ErrCellNotFound):
		status = http.StatusNotFound
		code = api.NotebookEditingErrorCodeNotFound
	case errors.Is(err, usecase.ErrIndexOutOfRange), errors.Is(err, usecase.ErrInvalidCellKind), errors.Is(err, usecase.ErrInvalidHash), errors.Is(err, usecase.ErrInvalidDocument):
	default:
		return 0, api.NotebookEditingError{}
	}
	return status, api.NotebookEditingError{Code: code, Message: err.Error()}
}

// AddNotebookCell добавляет ячейку по запросу r к актуальной редакции блокнота.
func (h *Handler) AddNotebookCell(ctx context.Context, req api.AddNotebookCellRequestObject) (api.AddNotebookCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.AddNotebookCell400JSONResponse{Code: api.NotebookEditingErrorCodeValidationError, Message: err.Error()}, nil
	}
	result, err := h.uc.AddCell(ctx, req.Id, userID(ctx), hash, domain.CellKind(req.Body.Kind), req.Body.Source, req.Body.Index)
	if err != nil {
		switch {
		case errors.Is(err, usecase.ErrTooManyCells), errors.Is(err, usecase.ErrTooLarge):
			return api.AddNotebookCell413JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
		case errors.Is(err, productconfig.ErrUnavailable):
			return api.AddNotebookCell503JSONResponse{Code: api.ErrorCodeOnlineconfUnavailable, Message: err.Error()}, nil
		}
		status, body := editingError(err)
		switch status {
		case http.StatusBadRequest:
			return api.AddNotebookCell400JSONResponse(body), nil
		case http.StatusNotFound:
			return api.AddNotebookCell404JSONResponse(body), nil
		case http.StatusConflict:
			return api.AddNotebookCell409JSONResponse(body), nil
		default:
			return nil, err
		}
	}
	return api.AddNotebookCell201JSONResponse{Body: api.NotebookCellChange{Hash: result.Hash, Cell: toAPICell(result.Cell)}, Headers: api.AddNotebookCell201ResponseHeaders{ETag: quotedETag(result.Hash)}}, nil
}

// EditNotebookCell изменяет ячейку, выбранную в r, с проверкой редакции.
func (h *Handler) EditNotebookCell(ctx context.Context, req api.EditNotebookCellRequestObject) (api.EditNotebookCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.EditNotebookCell400JSONResponse{Code: api.NotebookEditingErrorCodeValidationError, Message: err.Error()}, nil
	}
	result, err := h.uc.EditCell(ctx, req.Id, userID(ctx), hash, req.CellId, req.Body.Source)
	if errors.Is(err, usecase.ErrTooLarge) {
		return api.EditNotebookCell413JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	}
	if err != nil {
		status, body := editingError(err)
		switch status {
		case http.StatusBadRequest:
			return api.EditNotebookCell400JSONResponse(body), nil
		case http.StatusNotFound:
			return api.EditNotebookCell404JSONResponse(body), nil
		case http.StatusConflict:
			return api.EditNotebookCell409JSONResponse(body), nil
		default:
			return nil, err
		}
	}
	return api.EditNotebookCell200JSONResponse{Body: api.NotebookCellChange{Hash: result.Hash, Cell: toAPICell(result.Cell)}, Headers: api.EditNotebookCell200ResponseHeaders{ETag: quotedETag(result.Hash)}}, nil
}

// MoveNotebookCell меняет порядок ячеек по позиции и редакции из r.
func (h *Handler) MoveNotebookCell(ctx context.Context, req api.MoveNotebookCellRequestObject) (api.MoveNotebookCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.MoveNotebookCell400JSONResponse{Code: api.NotebookEditingErrorCodeValidationError, Message: err.Error()}, nil
	}
	result, err := h.uc.MoveCell(ctx, req.Id, userID(ctx), hash, req.CellId, req.Body.Index)
	if err != nil {
		status, body := editingError(err)
		switch status {
		case http.StatusBadRequest:
			return api.MoveNotebookCell400JSONResponse(body), nil
		case http.StatusNotFound:
			return api.MoveNotebookCell404JSONResponse(body), nil
		case http.StatusConflict:
			return api.MoveNotebookCell409JSONResponse(body), nil
		default:
			return nil, err
		}
	}
	return api.MoveNotebookCell200JSONResponse{Body: api.NotebookContentChange{Hash: result}, Headers: api.MoveNotebookCell200ResponseHeaders{ETag: quotedETag(result)}}, nil
}

// RemoveNotebookCell удаляет ячейку из актуальной редакции, указанной в r.
func (h *Handler) RemoveNotebookCell(ctx context.Context, req api.RemoveNotebookCellRequestObject) (api.RemoveNotebookCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.RemoveNotebookCell400JSONResponse{Code: api.NotebookEditingErrorCodeValidationError, Message: err.Error()}, nil
	}
	result, err := h.uc.RemoveCell(ctx, req.Id, userID(ctx), hash, req.CellId)
	if err != nil {
		status, body := editingError(err)
		switch status {
		case http.StatusBadRequest:
			return api.RemoveNotebookCell400JSONResponse(body), nil
		case http.StatusNotFound:
			return api.RemoveNotebookCell404JSONResponse(body), nil
		case http.StatusConflict:
			return api.RemoveNotebookCell409JSONResponse(body), nil
		default:
			return nil, err
		}
	}
	return api.RemoveNotebookCell200JSONResponse{Body: api.NotebookContentChange{Hash: result}, Headers: api.RemoveNotebookCell200ResponseHeaders{ETag: quotedETag(result)}}, nil
}
