// Package domain содержит типы, которые передаются между слоями блокнотов.
package domain

import (
	"encoding/json"
	"time"
)

// CellKind совпадает с cell_type в файле .ipynb.
type CellKind string

const (
	CellKindCode     CellKind = "code"
	CellKindMarkdown CellKind = "markdown"
)

// Cell хранит блок; ID уникален внутри блокнота.
type Cell struct {
	ID             string
	Kind           CellKind
	Source         string
	SourceVersion  string
	Metadata       json.RawMessage
	Extra          map[string]json.RawMessage
	Outputs        json.RawMessage
	ExecutionCount *int64
	Attachments    json.RawMessage
	// Presence сохраняет необязательные поля при экспорте в ipynb.
	OutputTruncated    bool
	HasRuntimeMetadata bool
	HasExecutionCount  bool
}

// Notebook содержит согласованный снимок метаданных, полей документа и упорядоченных ячеек.
type Notebook struct {
	ID                int64
	OwnerID           int64
	Name              string
	Revision          string
	PreviewCode       string
	SizeBytes         int64
	Document          Document
	CellsCount        int
	CommentsCount     int64
	CellCommentsCount map[string]int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Cells             []Cell
	LinkToken         *string
	Access            NotebookAccess
}

// NotebookSummary нужен списку: только база, без файла.
type NotebookSummary struct {
	OwnerID          int64
	OwnerLogin       string
	Role             NotebookListRole
	IsShared         bool
	PreviewCode      string
	HasActiveSession bool
	ID               int64
	Name             string
	CellsCount       int
	CommentsCount    int64
	UpdatedAt        time.Time
}

// Content — согласованный снимок содержимого и непрозрачного токена редакции.
type Content struct {
	Hash  string
	Cells []Cell
}

// CellChange возвращает изменённый блок и хеш новой редакции блокнота.
type CellChange struct {
	Hash string
	Cell Cell
}

// Document содержит поля верхнего уровня ipynb, без ячеек.
type Document struct {
	NBFormat      int
	NBFormatMinor int
	Metadata      json.RawMessage
	Extra         map[string]json.RawMessage
}
