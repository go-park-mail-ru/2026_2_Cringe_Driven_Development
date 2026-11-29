package postgres

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceguard"
	"github.com/jackc/pgx/v5"
)

// CheckOwner проверяет сокрытие чужого блокнота до валидации или сетевого разрешения логинов.
func (r *NotebookRepository) CheckOwner(ctx context.Context, id, ownerID int64) error {
	var found int64
	err := r.db.QueryRow(ctx, "SELECT id FROM workspace.notebooks WHERE id=$1 AND owner_id=$2", id, ownerID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.ErrNotebookNotFound
	}
	return err
}

// GetSharing проверяет владельца и читает персональные роли в одном снимке.
func (r *NotebookRepository) GetSharing(ctx context.Context, id, ownerID int64) (domain.SharingSettings, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.SharingSettings{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
		return domain.SharingSettings{}, err
	}
	var found int64
	err = tx.QueryRow(ctx, `SELECT id FROM workspace.notebooks WHERE id=$1 AND owner_id=$2`, id, ownerID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SharingSettings{}, usecase.ErrNotebookNotFound
	}
	if err != nil {
		return domain.SharingSettings{}, err
	}
	readers, err := readReaders(ctx, tx, id)
	if err != nil {
		return domain.SharingSettings{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.SharingSettings{}, err
	}
	return domain.SharingSettings{Readers: readers}, nil
}

// readReaders возвращает только принадлежащие Workspace ссылки на пользователей.
func readReaders(ctx context.Context, tx pgx.Tx, id int64) ([]domain.NotebookReader, error) {
	rows, err := tx.Query(ctx, `SELECT user_id,role FROM workspace.notebook_readers WHERE notebook_id=$1 ORDER BY user_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	readers := make([]domain.NotebookReader, 0)
	for rows.Next() {
		var r domain.NotebookReader
		if err = rows.Scan(&r.ID, &r.Role); err != nil {
			return nil, err
		}
		readers = append(readers, r)
	}
	return readers, rows.Err()
}

// PatchSharing изменяет одну запись ACL. nil отзывает роль читателя.
func (r *NotebookRepository) PatchSharing(ctx context.Context, id, ownerID, readerID int64, role *domain.ShareRole) error {
	return r.updateSharing(ctx, id, ownerID, []int64{ownerID, readerID}, func(tx pgx.Tx, n domain.Notebook, guards map[int64]workspaceguard.Guard) error {
		if readerID == ownerID {
			return nil
		}
		if role == nil {
			_, err := tx.Exec(ctx, `DELETE FROM workspace.notebook_readers WHERE notebook_id=$1 AND user_id=$2`, n.ID, readerID)
			return err
		}
		if guards[readerID].Deleting {
			return usecase.ErrUnknownLogin
		}
		_, err := tx.Exec(ctx, `INSERT INTO workspace.notebook_readers(notebook_id,user_id,role) VALUES($1,$2,$3)
            ON CONFLICT (notebook_id,user_id) DO UPDATE SET role=EXCLUDED.role`, n.ID, readerID, *role)
		return err
	})
}

// GetPublicLink возвращает токен владельцу без обращения к списку читателей.
func (r *NotebookRepository) GetPublicLink(ctx context.Context, id, ownerID int64) (*string, error) {
	var token *string
	err := r.db.QueryRow(ctx, `SELECT link_token FROM workspace.notebooks WHERE id=$1 AND owner_id=$2`, id, ownerID).Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, usecase.ErrNotebookNotFound
	}
	return token, err
}

// SetPublicLink возвращает текущий токен, создаёт его при необходимости или отзывает ссылку.
func (r *NotebookRepository) SetPublicLink(ctx context.Context, id, ownerID int64, enabled bool) (*string, error) {
	var token *string
	err := r.updateSharing(ctx, id, ownerID, []int64{ownerID}, func(tx pgx.Tx, n domain.Notebook, _ map[int64]workspaceguard.Guard) error {
		if enabled && n.LinkToken != nil {
			token = n.LinkToken
			return nil
		}
		if !enabled && n.LinkToken == nil {
			return nil
		}
		if enabled {
			var random [32]byte
			_, _ = rand.Read(random[:])
			value := base64.RawURLEncoding.EncodeToString(random[:])
			token = &value
		}
		_, err := tx.Exec(ctx, `UPDATE workspace.notebooks SET link_token=$2 WHERE id=$1`, n.ID, token)
		return err
	})
	if err != nil {
		return nil, err
	}
	return token, nil
}

// updateSharing блокирует пользователей перед строкой блокнота, как удаление аккаунта и операции с ACL.
func (r *NotebookRepository) updateSharing(ctx context.Context, id, ownerID int64, users []int64, update func(pgx.Tx, domain.Notebook, map[int64]workspaceguard.Guard) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	guards, err := workspaceguard.Lock(ctx, tx, users...)
	if err != nil {
		return err
	}
	if guards[ownerID].Deleting {
		return authn.ErrInvalidSession
	}
	n, err := scanNotebook(tx.QueryRow(ctx, selectNotebook+` FOR UPDATE`, id, ownerID))
	if err != nil {
		return err
	}
	if err := update(tx, n, guards); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
