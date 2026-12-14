package delivery

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httpjson"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/principal"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/usecase"
)

// EnableTwoFactorAuth возвращает данные настройки, не активируя секрет.
func (h *Handler) EnableTwoFactorAuth(ctx context.Context, _ api.EnableTwoFactorAuthRequestObject) (api.EnableTwoFactorAuthResponseObject, error) {
	id, ok := principal.UserIDFromContext(ctx)
	if !ok {
		return twoFactorFailure{status: 401, body: api.Error{Code: api.ErrorCodeUnauthorized, Message: "authentication required"}}, nil
	}
	setup, err := h.uc.EnableTwoFactor(ctx, id)
	if err != nil {
		failure := mapTwoFactorError(err)
		if failure != nil {
			return *failure, nil
		}
		return nil, err
	}
	return api.EnableTwoFactorAuth200JSONResponse{Body: api.TwoFactorSetupResponse{QrCode: setup.QRCode, Secret: setup.Secret}, Headers: api.EnableTwoFactorAuth200ResponseHeaders{CacheControl: "no-store"}}, nil
}

// ConfirmTwoFactorAuth включает 2FA только после использования валидного кода.
func (h *Handler) ConfirmTwoFactorAuth(ctx context.Context, req api.ConfirmTwoFactorAuthRequestObject) (api.ConfirmTwoFactorAuthResponseObject, error) {
	id, ok := principal.UserIDFromContext(ctx)
	if !ok {
		return twoFactorFailure{status: 401, body: api.Error{Code: api.ErrorCodeUnauthorized, Message: "authentication required"}}, nil
	}
	if req.Body == nil {
		return *mapTwoFactorError(usecase.ErrValidation), nil
	}
	err := h.uc.ConfirmTwoFactor(ctx, id, req.Body.UserCode)
	if err != nil {
		failure := mapTwoFactorError(err)
		if failure != nil {
			return *failure, nil
		}
		return nil, err
	}
	return api.ConfirmTwoFactorAuth200Response{}, nil
}

// DisableTwoFactorAuth проверяет пароль аккаунта перед удалением его секрета.
func (h *Handler) DisableTwoFactorAuth(ctx context.Context, req api.DisableTwoFactorAuthRequestObject) (api.DisableTwoFactorAuthResponseObject, error) {
	id, ok := principal.UserIDFromContext(ctx)
	if !ok {
		return twoFactorFailure{status: 401, body: api.Error{Code: api.ErrorCodeUnauthorized, Message: "authentication required"}}, nil
	}
	if req.Body == nil {
		return *mapTwoFactorError(usecase.ErrValidation), nil
	}
	err := h.uc.DisableTwoFactor(ctx, id, req.Body.Password)
	if err != nil {
		failure := mapTwoFactorError(err)
		if failure != nil {
			return *failure, nil
		}
		return nil, err
	}
	return api.DisableTwoFactorAuth200Response{}, nil
}

// twoFactorFailure содержит статус и тело отказа двухфакторной операции.
type twoFactorFailure struct {
	status int
	body   api.Error
}

// mapTwoFactorError классифицирует прикладные ошибки двухфакторной аутентификации.
func mapTwoFactorError(err error) *twoFactorFailure {
	f := &twoFactorFailure{}
	switch {
	case errors.Is(err, usecase.ErrValidation):
		f.status = 400
		f.body = api.Error{Code: api.ErrorCodeValidationError, Message: "invalid 2FA state or request"}
	case errors.Is(err, usecase.ErrInvalidTOTP):
		f.status = 401
		f.body = api.Error{Code: api.ErrorCodeInvalidTotp, Message: "invalid or already used TOTP code"}
	case errors.Is(err, usecase.ErrUserNotFound):
		f.status = 401
		f.body = api.Error{Code: api.ErrorCodeUnauthorized, Message: "authentication required"}
	case errors.Is(err, usecase.ErrInvalidCurrentPassword):
		f.status = 403
		f.body = api.Error{Code: api.ErrorCodeInvalidCurrentPassword, Message: "invalid current password"}
	case errors.Is(err, usecase.ErrRateLimited):
		f.status = 429
		f.body = api.Error{Code: api.ErrorCodeRateLimited, Message: "too many requests"}
	default:
		return nil
	}
	return f
}

// write отправляет отказ двухфакторной операции клиенту.
func (f twoFactorFailure) write(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	return httpjson.Encode(w, f.body)
}

// VisitEnableTwoFactorAuthResponse записывает параметры настройки двухфакторной аутентификации.
func (f twoFactorFailure) VisitEnableTwoFactorAuthResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// VisitConfirmTwoFactorAuthResponse подтверждает включение двухфакторной аутентификации HTTP-ответом.
func (f twoFactorFailure) VisitConfirmTwoFactorAuthResponse(w http.ResponseWriter) error {
	return f.write(w)
}

// VisitDisableTwoFactorAuthResponse подтверждает отключение двухфакторной аутентификации HTTP-ответом.
func (f twoFactorFailure) VisitDisableTwoFactorAuthResponse(w http.ResponseWriter) error {
	return f.write(w)
}
