// Package delivery содержит HTTP-ручки блокнотов.
package delivery

import (
	"context"
	"errors"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/principal"
)

// Handler реализует ручки блокнотов из api.StrictServerInterface.
type Handler struct {
	uc usecase.Usecase
}

// NewHandler принимает usecase блокнотов.
func NewHandler(uc usecase.Usecase) *Handler {
	return &Handler{uc: uc}
}

// ListNotebooks возвращает карточки доступных пользователю блокнотов.
func (h *Handler) ListNotebooks(ctx context.Context, req api.ListNotebooksRequestObject) (api.ListNotebooksResponseObject, error) {
	input := usecase.ListInput{Limit: req.Params.Limit, Cursor: req.Params.Cursor}
	if req.Params.Search != nil {
		input.Search = *req.Params.Search
	}
	if req.Params.Access != nil {
		input.Access = usecase.ListAccess(*req.Params.Access)
	}
	page, err := h.uc.List(ctx, userID(ctx), input)
	if errors.Is(err, usecase.ErrInvalidList) {
		return api.ListNotebooks400JSONResponse{Code: api.ErrorCodeValidationError, Message: usecase.ErrInvalidList.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	resp := api.ListNotebooks200JSONResponse{Items: make([]api.NotebookSummary, 0, len(page.Items)), NextCursor: page.NextCursor, MatchedCount: page.MatchedCount, TotalCount: page.TotalCount}
	for _, n := range page.Items {
		resp.Items = append(resp.Items, api.NotebookSummary{
			Id:               n.ID,
			PreviewCode:      n.PreviewCode,
			HasActiveSession: n.HasActiveSession,
			Name:             n.Name,
			OwnerLogin:       n.OwnerLogin,
			Role:             api.NotebookSummaryRole(n.Role),
			IsShared:         n.IsShared,
			CellsCount:       n.CellsCount,
			CommentsCount:    n.CommentsCount,
			UpdatedAt:        n.UpdatedAt,
		})
	}
	return resp, nil
}

// CreateNotebook отвечает 201 с новым блокнотом или 400 на пустое имя.
func (h *Handler) CreateNotebook(ctx context.Context, req api.CreateNotebookRequestObject) (api.CreateNotebookResponseObject, error) {
	n, err := h.uc.Create(ctx, userID(ctx), req.Body.Name)
	switch {
	case errors.Is(err, usecase.ErrEmptyName), errors.Is(err, usecase.ErrInvalidName):
		return api.CreateNotebook400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.CreateNotebook201JSONResponse(toAPINotebook(n)), nil
}

// GetNotebook отвечает 200 с блоками или 404 на чужой блокнот.
func (h *Handler) GetNotebook(ctx context.Context, req api.GetNotebookRequestObject) (api.GetNotebookResponseObject, error) {
	n, err := h.uc.Get(ctx, req.Id, userID(ctx))
	switch {
	case errors.Is(err, usecase.ErrNotebookNotFound):
		return api.GetNotebook404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.GetNotebook200JSONResponse{Body: toAPINotebook(n), Headers: api.GetNotebook200ResponseHeaders{CacheControl: noStore()}}, nil
}

// CreateCell отвечает 201 с новым блоком; 413 означает достижение лимита ячеек.
func (h *Handler) CreateCell(ctx context.Context, req api.CreateCellRequestObject) (api.CreateCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.CreateCell400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	}
	cell, err := h.uc.CreateCell(ctx, req.Id, userID(ctx), hash, domain.CellKind(req.Body.Kind), req.Body.Index)
	switch {
	case errors.Is(err, usecase.ErrNotebookNotFound):
		return api.CreateCell404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrNotebookConflict):
		return api.CreateCell409JSONResponse{Code: api.NotebookEditingErrorCodeNotebookConflict, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrIndexOutOfRange), errors.Is(err, usecase.ErrInvalidHash), errors.Is(err, usecase.ErrInvalidCellKind), errors.Is(err, usecase.ErrInvalidDocument):
		return api.CreateCell400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrTooManyCells):
		return api.CreateCell413JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case errors.Is(err, productconfig.ErrUnavailable):
		return api.CreateCell503JSONResponse{Code: api.ErrorCodeOnlineconfUnavailable, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.CreateCell201JSONResponse(toAPICell(cell)), nil
}

// DeleteCell отвечает 204 или 404, если нет блокнота или блока.
func (h *Handler) DeleteCell(ctx context.Context, req api.DeleteCellRequestObject) (api.DeleteCellResponseObject, error) {
	hash, err := parseIfMatch(req.Params.IfMatch)
	if err != nil {
		return api.DeleteCell400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	}
	err = h.uc.DeleteCell(ctx, req.Id, userID(ctx), hash, req.Index)
	switch {
	case errors.Is(err, usecase.ErrNotebookConflict):
		return api.DeleteCell409JSONResponse{Code: api.NotebookEditingErrorCodeNotebookConflict, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrInvalidHash):
		return api.DeleteCell400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrNotebookNotFound), errors.Is(err, usecase.ErrCellNotFound):
		return api.DeleteCell404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.DeleteCell204Response{}, nil
}

// userID возвращает 0 для гостя; защищённые операции проверяет Validator.
func userID(ctx context.Context) int64 {
	id, _ := principal.UserIDFromContext(ctx)
	return id
}

// toAPINotebook переводит блокнот домена в контракт HTTP.
func toAPINotebook(n domain.Notebook) api.Notebook {
	cells := make([]api.Cell, 0, len(n.Cells))
	for _, c := range n.Cells {
		cells = append(cells, toAPICell(c))
	}
	cellCommentsCount := n.CellCommentsCount
	if cellCommentsCount == nil {
		cellCommentsCount = map[string]int64{}
	}
	return api.Notebook{
		CommentsCount:     n.CommentsCount,
		CellCommentsCount: cellCommentsCount,
		Access:            api.NotebookAccess{IsOwner: n.Access.IsOwner, CanEdit: n.Access.CanEdit, CanManageSharing: n.Access.CanManageSharing, CanClone: n.Access.CanClone, CanComment: n.Access.CanComment},
		Id:                n.ID,
		Name:              n.Name,
		Cells:             cells,
		CreatedAt:         n.CreatedAt,
		UpdatedAt:         n.UpdatedAt,
	}
}

// toAPICell переводит ячейку домена в контракт HTTP.
func toAPICell(c domain.Cell) api.Cell {
	return api.Cell{Id: c.ID, Kind: api.CellKind(c.Kind), Source: c.Source}
}
