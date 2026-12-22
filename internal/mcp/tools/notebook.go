package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"unicode/utf8"

	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

type notebookSummary struct {
	ID   string             `json:"notebook_id"`
	Name string             `json:"name"`
	Role N.NotebookListRole `json:"role"`
}

func (r *Registry) listNotebooks(ctx context.Context, t target, args map[string]string) (any, error) {
	input := notebooks.ListInput{Search: args["search"]}
	if raw, ok := args["limit"]; ok {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			return nil, badArguments()
		}
		input.Limit = &limit
	}
	if cursor, ok := args["cursor"]; ok {
		input.Cursor = &cursor
	}
	page, err := r.notebooks.List(ctx, t.userID, input)
	if err != nil {
		return nil, err
	}
	items := make([]notebookSummary, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, notebookSummary{ID: strconv.FormatInt(item.ID, 10), Name: item.Name, Role: item.Role})
	}
	return map[string]any{"items": items, "next_cursor": page.NextCursor}, nil
}

type cellSummary struct {
	ID   string `json:"cell_id"`
	Kind string `json:"type"`
}

func (r *Registry) readNotebook(ctx context.Context, t target, _ map[string]string) (any, error) {
	book, err := r.notebooks.ReadableCellIndex(ctx, t.notebookID, t.userID)
	if err != nil {
		return nil, err
	}
	cells := make([]cellSummary, 0, len(book.Cells))
	for _, cell := range book.Cells {
		cells = append(cells, cellSummary{ID: cell.ID, Kind: string(cell.Kind)})
	}
	return map[string]any{"revision": book.Hash, "cells": cells}, nil
}

func (r *Registry) readCell(ctx context.Context, t target, args map[string]string) (any, error) {
	change, position, err := r.notebooks.ReadableCell(ctx, t.notebookID, t.userID, args["cell_id"], outputLimit)
	if err != nil {
		return nil, err
	}
	cell := change.Cell
	var outputs []json.RawMessage
	if len(cell.Outputs) != 0 {
		if err := json.Unmarshal(cell.Outputs, &outputs); err != nil {
			return nil, err
		}
	}
	outputs, truncated := limitOutputs(outputs)
	source := cell.Source
	if len(source) > 64<<10 {
		cut := 64 << 10
		for !utf8.RuneStart(source[cut]) {
			cut--
		}
		source = source[:cut]
	}
	return map[string]any{"revision": change.Hash, "position": position, "cell_id": cell.ID, "type": string(cell.Kind),
		"source": source, "source_hash": sourceHash(cell.Source), "outputs": outputs, "execution_count": cell.ExecutionCount,
		"source_truncated": len(source) != len(cell.Source), "output_truncated": cell.OutputTruncated || truncated}, nil
}

func (r *Registry) editCell(ctx context.Context, t target, args map[string]string) (any, error) {
	change, err := r.notebooks.EditCell(ctx, t.notebookID, t.userID, args["expected_revision"], args["cell_id"], args["source"])
	if err != nil {
		return nil, err
	}
	return map[string]any{"revision": change.Hash, "source_hash": sourceHash(change.Cell.Source)}, nil
}

func sourceHash(s string) string {
	hash := sha256.Sum256([]byte(s))
	return hex.EncodeToString(hash[:])
}

const outputLimit = 192 << 10

func limitOutputs(outputs []json.RawMessage) ([]json.RawMessage, bool) {
	kept := make([]json.RawMessage, 0, min(len(outputs), 128))
	var size int
	for _, output := range outputs {
		encoded, err := json.Marshal(output)
		if err != nil || len(encoded)+size+1 > outputLimit {
			return kept, true
		}
		size += len(encoded) + 1
		kept = append(kept, encoded)
	}
	return kept, false
}
