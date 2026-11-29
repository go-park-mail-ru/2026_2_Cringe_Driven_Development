package usecase

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
)

var readerLogin = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

// NormalizeName сохраняет общие правила создания, переименования и копирования.
func NormalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrEmptyName
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 128 || strings.ContainsRune(name, 0) {
		return "", ErrInvalidName
	}
	return name, nil
}

// ErrUnknownLogin обозначает отсутствующего адресата.
var ErrUnknownLogin = errors.New("unknown login")

// GetSharing читает IDs локально и актуальные логины через batch-порт владельца пользователей.
func (uc *NotebookUsecase) GetSharing(ctx context.Context, id, ownerID int64) (domain.SharingSettings, error) {
	for attempt := 0; attempt < 2; attempt++ {
		settings, err := uc.repo.GetSharing(ctx, id, ownerID)
		if err != nil {
			return domain.SharingSettings{}, err
		}
		if len(settings.Readers) == 0 {
			return settings, nil
		}
		if uc.users == nil {
			return domain.SharingSettings{}, ErrUserDirectoryUnavailable
		}
		ids := make([]int64, 0, len(settings.Readers))
		for _, r := range settings.Readers {
			ids = append(ids, r.ID)
		}
		users := make(map[int64]domain.NotebookReader, len(ids))
		for batch := range slices.Chunk(ids, 100) {
			resolved, err := uc.users.BatchGet(ctx, batch)
			if err != nil {
				return domain.SharingSettings{}, err
			}
			maps.Copy(users, resolved)
		}
		if result, ok := decorateSharing(settings, users); ok {
			return result, nil
		}
	}
	return domain.SharingSettings{}, ErrUserDirectoryInconsistent
}

// GetShared читает снимок по действующему токену для пользователя с сессией.
func (uc *NotebookUsecase) GetShared(ctx context.Context, token string, userID int64, includeCommentCounts bool) (domain.Notebook, error) {
	return uc.repo.GetShared(ctx, token, userID, includeCommentCounts)
}

func (uc *NotebookUsecase) Clone(ctx context.Context, id, userID int64, name string) (domain.Notebook, error) {
	if userID <= 0 {
		return domain.Notebook{}, ErrNotebookNotFound
	}
	name, err := NormalizeName(name)
	if err != nil {
		return domain.Notebook{}, err
	}
	n, err := uc.repo.Clone(ctx, id, userID, name)
	if err != nil {
		return domain.Notebook{}, err
	}
	n.Access = domain.AccessFor(n.OwnerID, userID)
	return n, nil
}

// CheckRead доступен сценариям комментариев без предоставления прав изменения.
func (uc *NotebookUsecase) CheckRead(ctx context.Context, id, userID int64) error {
	return uc.repo.CheckRead(ctx, id, userID)
}

// PatchSharing разрешает логин через Identity и меняет доступ одного читателя.
func (uc *NotebookUsecase) PatchSharing(ctx context.Context, id, ownerID int64, login string, role *domain.ShareRole) error {
	if err := uc.repo.CheckOwner(ctx, id, ownerID); err != nil {
		return err
	}
	if !readerLogin.MatchString(login) || (role != nil && *role != domain.RoleViewer && *role != domain.RoleCommenter) {
		return ErrInvalidSharing
	}
	if uc.users == nil {
		return ErrUserDirectoryUnavailable
	}
	login = strings.ToLower(login)
	resolved, err := uc.users.ResolveLogins(ctx, []string{login})
	if err != nil {
		return err
	}
	if len(resolved) != 1 {
		return ErrUserDirectoryInconsistent
	}
	entry := resolved[0]
	if !entry.Found {
		return ErrUnknownLogin
	}
	if strings.ToLower(entry.Login) != login || entry.User.ID <= 0 {
		return ErrUserDirectoryInconsistent
	}
	return uc.repo.PatchSharing(ctx, id, ownerID, entry.User.ID, role)
}

// GetPublicLink возвращает действующий токен или nil владельцу блокнота.
func (uc *NotebookUsecase) GetPublicLink(ctx context.Context, id, ownerID int64) (*string, error) {
	return uc.repo.GetPublicLink(ctx, id, ownerID)
}

// SetPublicLink создаёт или отзывает публичную ссылку по запросу владельца.
func (uc *NotebookUsecase) SetPublicLink(ctx context.Context, id, ownerID int64, enabled bool) (*string, error) {
	return uc.repo.SetPublicLink(ctx, id, ownerID, enabled)
}
