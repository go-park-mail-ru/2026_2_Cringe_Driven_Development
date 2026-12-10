package pdf

import (
	"errors"
	"os"
)

// NewTempBuffer создаёт приватный временный файл, который удаляется при закрытии.
func NewTempBuffer() (*TempBuffer, error) {
	file, err := os.CreateTemp("", "cellestial-pdf-*")
	if err != nil {
		return nil, err
	}
	return &TempBuffer{File: file}, nil
}

// TempBuffer хранит снимок IPYNB или готовый PDF во время экспорта.
type TempBuffer struct {
	*os.File
}

// Close закрывает файл и в любом случае пытается удалить его.
func (b *TempBuffer) Close() error {
	return errors.Join(b.File.Close(), os.Remove(b.Name()))
}
