package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"unicode/utf8"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
)

type cellSummary struct {
	ID   string `json:"cell_id"`
	Kind string `json:"type"`
}

func (r *Registry) readNotebook(ctx context.Context, g oauth.Grant, _ map[string]string) (any, error) {
	book, err := r.notebooks.ReadableCellIndex(ctx, g.NotebookID, g.UserID)
	if err != nil {
		return nil, err
	}
	cells := make([]cellSummary, 0, len(book.Cells))
	for _, cell := range book.Cells {
		cells = append(cells, cellSummary{ID: cell.ID, Kind: string(cell.Kind)})
	}
	return map[string]any{"revision": book.Hash, "cells": cells}, nil
}

func (r *Registry) readCell(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	change, position, err := r.notebooks.ReadableCell(ctx, g.NotebookID, g.UserID, args["cell_id"], outputLimit)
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

func (r *Registry) editCell(ctx context.Context, g oauth.Grant, args map[string]string) (any, error) {
	change, err := r.notebooks.EditCell(ctx, g.NotebookID, g.UserID, args["expected_revision"], args["cell_id"], args["source"])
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
