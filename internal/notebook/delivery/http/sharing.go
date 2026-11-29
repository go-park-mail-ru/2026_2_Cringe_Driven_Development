package delivery

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
)

func noStore() *string { value := "no-store"; return &value }

func toAPISharing(settings domain.SharingSettings) api.NotebookSharing {
	readers := make([]api.NotebookReader, 0, len(settings.Readers))
	for _, reader := range settings.Readers {
		readers = append(readers, api.NotebookReader{Login: reader.Login, Role: api.ShareRole(reader.Role)})
	}
	return api.NotebookSharing{Readers: readers}
}

func (h *Handler) GetNotebookSharing(ctx context.Context, req api.GetNotebookSharingRequestObject) (api.GetNotebookSharingResponseObject, error) {
	settings, err := h.uc.GetSharing(ctx, req.Id, userID(ctx))
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.GetNotebookSharing404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetNotebookSharing200JSONResponse{Body: toAPISharing(settings), Headers: api.GetNotebookSharing200ResponseHeaders{CacheControl: noStore()}}, nil
}

// PatchNotebookSharing выдаёт или отзывает персональную роль одного читателя.
func (h *Handler) PatchNotebookSharing(ctx context.Context, req api.PatchNotebookSharingRequestObject) (api.PatchNotebookSharingResponseObject, error) {
	var role *domain.ShareRole
	if req.Body == nil || json.Unmarshal(req.Body.Role, &role) != nil {
		return api.PatchNotebookSharing400JSONResponse{Code: api.ErrorCodeValidationError, Message: "login and role are required"}, nil
	}
	err := h.uc.PatchSharing(ctx, req.Id, userID(ctx), req.Body.Login, role)
	switch {
	case errors.Is(err, usecase.ErrNotebookNotFound):
		return api.PatchNotebookSharing404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrUnknownLogin):
		return api.PatchNotebookSharing400JSONResponse{Code: api.ErrorCodeUnknownLogin, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrInvalidSharing):
		return api.PatchNotebookSharing400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.PatchNotebookSharing204Response{}, nil
}

// GetNotebookPublicLink возвращает владельцу действующий токен или null.
func (h *Handler) GetNotebookPublicLink(ctx context.Context, req api.GetNotebookPublicLinkRequestObject) (api.GetNotebookPublicLinkResponseObject, error) {
	token, err := h.uc.GetPublicLink(ctx, req.Id, userID(ctx))
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.GetNotebookPublicLink404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetNotebookPublicLink200JSONResponse{Body: api.NotebookPublicLink{LinkToken: token}, Headers: api.GetNotebookPublicLink200ResponseHeaders{CacheControl: noStore()}}, nil
}

// PutNotebookPublicLink включает ссылку и возвращает действующий токен.
func (h *Handler) PutNotebookPublicLink(ctx context.Context, req api.PutNotebookPublicLinkRequestObject) (api.PutNotebookPublicLinkResponseObject, error) {
	token, err := h.uc.SetPublicLink(ctx, req.Id, userID(ctx), true)
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.PutNotebookPublicLink404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.PutNotebookPublicLink200JSONResponse{Body: api.NotebookPublicLink{LinkToken: token}, Headers: api.PutNotebookPublicLink200ResponseHeaders{CacheControl: noStore()}}, nil
}

// DeleteNotebookPublicLink отзывает ссылку, включая повторный запрос.
func (h *Handler) DeleteNotebookPublicLink(ctx context.Context, req api.DeleteNotebookPublicLinkRequestObject) (api.DeleteNotebookPublicLinkResponseObject, error) {
	_, err := h.uc.SetPublicLink(ctx, req.Id, userID(ctx), false)
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.DeleteNotebookPublicLink404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.DeleteNotebookPublicLink204Response{}, nil
}

func (h *Handler) CloneNotebook(ctx context.Context, req api.CloneNotebookRequestObject) (api.CloneNotebookResponseObject, error) {
	if req.Body == nil {
		return api.CloneNotebook400JSONResponse{Code: api.ErrorCodeValidationError, Message: "name is required"}, nil
	}
	n, err := h.uc.Clone(ctx, req.Id, userID(ctx), req.Body.Name)
	switch {
	case errors.Is(err, usecase.ErrNotebookNotFound):
		return api.CloneNotebook404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrEmptyName), errors.Is(err, usecase.ErrInvalidName):
		return api.CloneNotebook400JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case errors.Is(err, usecase.ErrTooLarge), errors.Is(err, usecase.ErrTooManyCells):
		return api.CloneNotebook413JSONResponse{Code: api.ErrorCodeValidationError, Message: err.Error()}, nil
	case err != nil:
		return nil, err
	}
	return api.CloneNotebook201JSONResponse(toAPINotebook(n)), nil
}

// GetSharedNotebook возвращает метаданные по действующему токену.
func (h *Handler) GetSharedNotebook(ctx context.Context, req api.GetSharedNotebookRequestObject) (api.GetSharedNotebookResponseObject, error) {
	n, err := h.uc.GetShared(ctx, req.Token, userID(ctx), true)
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.GetSharedNotebook404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetSharedNotebook200JSONResponse{Body: toAPINotebook(n), Headers: api.GetSharedNotebook200ResponseHeaders{CacheControl: noStore()}}, nil
}

// GetSharedNotebookContent возвращает снимок содержимого по действующему токену.
func (h *Handler) GetSharedNotebookContent(ctx context.Context, req api.GetSharedNotebookContentRequestObject) (api.GetSharedNotebookContentResponseObject, error) {
	n, err := h.uc.GetShared(ctx, req.Token, userID(ctx), false)
	if errors.Is(err, usecase.ErrNotebookNotFound) {
		return api.GetSharedNotebookContent404JSONResponse{Code: api.ErrorCodeNotFound, Message: err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	body, err := toAPIContent(domain.Content{Hash: n.Revision, Cells: n.Cells})
	if err != nil {
		return nil, err
	}
	return api.GetSharedNotebookContent200JSONResponse{Body: body, Headers: api.GetSharedNotebookContent200ResponseHeaders{CacheControl: noStore(), ETag: quotedETag(n.Revision)}}, nil
}
