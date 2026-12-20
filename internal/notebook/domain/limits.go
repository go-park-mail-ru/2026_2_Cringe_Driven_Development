package domain

import "errors"

// MaxCells ограничивает импорт, создание и добавление ячеек.
const MaxCells = 100

// MaxSourceBytes ограничивает исходный текст ячейки в байтах UTF-8.
const MaxSourceBytes = 1 << 20

// MaxNotebookBytes ограничивает полный сериализованный IPYNB.
const MaxNotebookBytes = 128 << 20

// ErrTooLarge означает превышение лимита данных блокнота.
var ErrTooLarge = errors.New("notebook size limit exceeded")
