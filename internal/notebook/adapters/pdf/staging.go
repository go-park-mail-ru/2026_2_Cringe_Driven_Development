package pdf

import (
	"errors"
	"os"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

// NewTempBuffer создаёт приватный временный файл, который удаляется при закрытии.
func NewTempBuffer() (usecase.PDFBuffer, error) {
	file, err := os.CreateTemp("", "cellestial-pdf-*")
	if err != nil {
		return nil, err
	}
	return &tempBuffer{File: file}, nil
}

// tempBuffer хранит снимок IPYNB или готовый PDF во время экспорта.
type tempBuffer struct {
	*os.File
}

// Close закрывает файл и в любом случае пытается удалить его.
func (b *tempBuffer) Close() error {
	return errors.Join(b.File.Close(), os.Remove(b.Name()))
}
