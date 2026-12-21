// Package mcp содержит типы каталога инструментов внешнего клиента.
package mcp

// Definition описывает инструмент и схемы его входа и результата.
type Definition struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	InputSchema  any    `json:"inputSchema"`
	OutputSchema any    `json:"outputSchema"`
}

// Text представляет совместимый текстовый блок MCP.
type Text struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Result содержит структурированный результат и его текстовое представление.
type Result struct {
	Content           []Text `json:"content"`
	StructuredContent any    `json:"structuredContent"`
	IsError           bool   `json:"isError"`
}

// OperationError задаёт короткий стабильный отказ инструмента.
type OperationError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error реализует error без внутренних деталей операции.
func (e OperationError) Error() string { return e.Code }

const (
	// ResponseLimit ограничивает полный ответ вместе с представлениями результата.
	ResponseLimit = 2 << 20
	// BodyLimit ограничивает запрос с учётом экранирования исходника.
	BodyLimit = 8 << 20
)
