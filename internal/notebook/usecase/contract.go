// Package usecase содержит бизнес-логику блокнотов.
package usecase

import (
	"context"
	"errors"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
)

// MaxCells ограничивает число блоков в блокноте.
const MaxCells = 1000

// Лимиты применяются к UTF-8 source и полному сериализованному ipynb в байтах.
const (
	MaxSourceBytes   = 64 * 1024
	MaxNotebookBytes = 128 * 1024 * 1024
)

var (
	ErrTooLarge         = domain.ErrTooLarge
	ErrNotebookConflict = errors.New("notebook content has changed")
	ErrInvalidHash      = errors.New("notebook hash is required")
	ErrInvalidCellKind  = errors.New("cell kind must be code or markdown")
	ErrNotebookNotFound = errors.New("notebook not found")
	ErrNotebookInUse    = errors.New("notebook is in use")
	ErrCellNotFound     = errors.New("cell not found")
	ErrInvalidSharing   = errors.New("invalid sharing settings")
	ErrInvalidName      = errors.New("notebook name must contain at most 128 Unicode characters")
	ErrEmptyName        = errors.New("notebook name is empty")
	ErrIndexOutOfRange  = errors.New("cell index is out of range")
	ErrTooManyCells     = errors.New("notebook already has the maximum number of cells")
)

// Usecase разделяет чтение посетителями и операции владельца.
type Usecase interface {
	Comments
	Import(ctx context.Context, ownerID int64, name string, raw []byte) (domain.Notebook, int, error)
	GetShared(ctx context.Context, token string, userID int64, includeCommentCounts bool) (domain.Notebook, error)
	GetSharing(ctx context.Context, id, ownerID int64) (domain.SharingSettings, error)
	PatchSharing(ctx context.Context, id, ownerID int64, login string, role *domain.ShareRole) error
	GetPublicLink(ctx context.Context, id, ownerID int64) (*string, error)
	SetPublicLink(ctx context.Context, id, ownerID int64, enabled bool) (*string, error)

	Clone(ctx context.Context, id, userID int64, name string) (domain.Notebook, error)
	CheckRead(ctx context.Context, id, userID int64) error
	Editing
	List(ctx context.Context, ownerID int64, input ListInput) (ListPage, error)
	// Create кладёт в новый блокнот один пустой блок кода.
	Create(ctx context.Context, ownerID int64, name string) (domain.Notebook, error)
	Get(ctx context.Context, id, ownerID int64) (domain.Notebook, error)
	// Rename меняет имя без изменения редакции или состояния runtime.
	Rename(ctx context.Context, id, ownerID int64, name string) (domain.Notebook, error)
	// DeleteNotebook удаляет ноутбук только после завершения его работы в runtime.
	DeleteNotebook(ctx context.Context, id, ownerID int64) error
	// CreateCell вставляет пустой блок на место index, а без index — в конец.
	CreateCell(ctx context.Context, id, ownerID int64, hash string, kind domain.CellKind, index *int) (domain.Cell, error)
	DeleteCell(ctx context.Context, id, ownerID int64, hash string, index int) error
}

// Editing проверяет непрозрачную ревизию ноутбука перед каждой операцией.
type Editing interface {
	Content(ctx context.Context, id, ownerID int64) (domain.Content, error)
	AddCell(ctx context.Context, id, ownerID int64, hash string, kind domain.CellKind, source string, index *int) (domain.CellChange, error)
	EditCell(ctx context.Context, id, ownerID int64, hash, cellID, source string) (domain.CellChange, error)
	MoveCell(ctx context.Context, id, ownerID int64, hash, cellID string, index int) (string, error)
	RemoveCell(ctx context.Context, id, ownerID int64, hash, cellID string) (string, error)
}
