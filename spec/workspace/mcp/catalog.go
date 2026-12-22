// Package mcpspec exposes the canonical Workspace MCP tool catalog.
package mcpspec

import _ "embed"

//go:embed tools.json
var toolCatalog string

func ToolCatalog() string { return toolCatalog }
