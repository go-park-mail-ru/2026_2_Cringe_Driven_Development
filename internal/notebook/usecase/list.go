package usecase

import (
	"context"
	"errors"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
)

// List возвращает страницу доступных пользователю блокнотов с учётом поиска, фильтра доступа и курсора.
func (uc *NotebookUsecase) List(ctx context.Context, userID int64, input ListInput) (ListPage, error) {
	limit := 24
	if input.Limit != nil {
		limit = *input.Limit
	}
	if limit < 1 || limit > 100 {
		return ListPage{}, ErrInvalidList
	}
	switch input.Access {
	case ListAccessAll, ListAccessOwned, ListAccessSharedWithMe:
	default:
		return ListPage{}, ErrInvalidList
	}
	search := strings.TrimSpace(input.Search)
	query := ListQuery{Search: search, Access: input.Access, Limit: limit}
	if input.Cursor != nil {
		position, err := uc.cursor.Decode(*input.Cursor, userID, search, input.Access)
		if err != nil {
			return ListPage{}, err
		}
		query.After = &position
	}
	page, hasMore, err := uc.readListPage(ctx, userID, query)
	if err != nil {
		return ListPage{}, err
	}
	if hasMore {
		last := page.Items[len(page.Items)-1]
		token, encodeErr := uc.cursor.Encode(userID, search, input.Access, ListPosition{UpdatedAt: last.UpdatedAt, ID: last.ID})
		if encodeErr != nil {
			return ListPage{}, encodeErr
		}
		page.NextCursor = &token
	}
	if page.Items == nil {
		page.Items = []domain.NotebookSummary{}
	}
	active, err := uc.sessions.ActiveNotebook(ctx, userID)
	if err != nil {
		return ListPage{}, err
	}
	for i := range page.Items {
		page.Items[i].HasActiveSession = active != 0 && page.Items[i].ID == active
	}
	return page, nil
}

// readListPage дополняет карточки страницы актуальными логинами владельцев.
func (uc *NotebookUsecase) readListPage(ctx context.Context, userID int64, query ListQuery) (ListPage, bool, error) {
	// Владелец мог исчезнуть в Identity между снимком Workspace и чтением каталога.
	for range 2 {
		rows, err := uc.repo.ListPage(ctx, userID, query)
		if err != nil {
			return ListPage{}, false, err
		}
		hasMore := len(rows.Items) > query.Limit
		items := rows.Items[:min(len(rows.Items), query.Limit)]
		ok, err := uc.decorateNotebookOwners(ctx, items)
		if err != nil {
			return ListPage{}, false, err
		}
		if ok {
			return ListPage{Items: items, MatchedCount: rows.MatchedCount, TotalCount: rows.TotalCount}, hasMore, nil
		}
	}
	return ListPage{}, false, ErrUserDirectoryInconsistent
}

// decorateNotebookOwners заполняет логины одним batch; false означает отсутствующий профиль.
func (uc *NotebookUsecase) decorateNotebookOwners(ctx context.Context, items []domain.NotebookSummary) (bool, error) {
	if len(items) == 0 {
		return true, nil
	}
	if uc.users == nil {
		return false, ErrUserDirectoryUnavailable
	}
	ids := make([]int64, 0, len(items))
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if !seen[item.OwnerID] {
			ids = append(ids, item.OwnerID)
			seen[item.OwnerID] = true
		}
	}
	users, err := uc.users.BatchGet(ctx, ids)
	if errors.Is(err, ErrUserDirectoryInconsistent) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for i := range items {
		id := items[i].OwnerID
		user, ok := users[id]
		if !ok || id <= 0 || user.ID != id || user.Login == "" {
			return false, nil
		}
		items[i].OwnerLogin = user.Login
	}
	return true, nil
}
