package app

import (
	"context"
	"errors"
	"strings"

	notebook "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	identity "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/domain"
	users "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/usecase"
)

// notebookUsers подключает каталог Identity в режиме единого процесса.
type notebookUsers struct {
	directory     *users.Directory
	avatarBaseURL string
}

// BatchGet возвращает найденные публичные профили по ID.
func (u notebookUsers) BatchGet(ctx context.Context, ids []int64) (map[int64]notebook.NotebookReader, error) {
	profiles, err := u.directory.ByIDs(ctx, ids)
	if err != nil {
		return nil, errors.Join(notebooks.ErrUserDirectoryUnavailable, err)
	}
	result := make(map[int64]notebook.NotebookReader, len(profiles))
	for _, profile := range profiles {
		result[profile.ID] = u.reader(profile)
	}
	return result, nil
}

// ResolveLogins возвращает результат для каждого логина в порядке запроса.
func (u notebookUsers) ResolveLogins(ctx context.Context, logins []string) ([]notebooks.UserResolution, error) {
	profiles, err := u.directory.ByLogins(ctx, logins)
	if err != nil {
		return nil, errors.Join(notebooks.ErrUserDirectoryUnavailable, err)
	}
	byLogin := make(map[string]notebook.NotebookReader, len(profiles))
	for _, profile := range profiles {
		byLogin[strings.ToLower(profile.Login)] = u.reader(profile)
	}
	result := make([]notebooks.UserResolution, 0, len(logins))
	for _, login := range logins {
		profile, found := byLogin[strings.ToLower(login)]
		result = append(result, notebooks.UserResolution{Login: login, User: profile, Found: found})
	}
	return result, nil
}

// reader преобразует публичный профиль Identity в тип Workspace.
func (u notebookUsers) reader(profile identity.UserSuggestion) notebook.NotebookReader {
	return notebook.NotebookReader{ID: profile.ID, Login: profile.Login, AvatarURL: identity.PublicAvatarURL(u.avatarBaseURL, profile.AvatarKey)}
}
