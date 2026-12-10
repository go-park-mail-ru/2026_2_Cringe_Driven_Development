package usecase

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
)

const (
	pdfInputLimit  = 16 << 20
	pdfOutputLimit = 32 << 20
	pdfTimeout     = 20 * time.Second
)

// PDFRenderer преобразует снимок IPYNB (input, size в байтах) в PDF с заголовком title.
// Запись в output завершается до возврата; отмена ctx прерывает преобразование.
type PDFRenderer interface {
	Render(ctx context.Context, title string, input io.Reader, size int64, output io.Writer) error
}

// PDFBuffer принимает последовательную запись и поддерживает чтение по смещению.
// Close освобождает временное хранилище.
type PDFBuffer interface {
	io.Writer
	io.ReaderAt
	io.Closer
}

// PreparedPDF хранит имя блокнота, размер в байтах и SHA-256 готового файла.
// Вызывающий закрывает Body после чтения, чтобы удалить временный файл.
type PreparedPDF struct {
	Name   string
	Size   int64
	Digest []byte
	Body   io.ReadCloser
}

// WithPDFExport подключает конвертер и фабрику пустых временных буферов.
// Один слот ограничивает число одновременно подготавливаемых PDF.
func WithPDFExport(renderer PDFRenderer, newBuffer func() (PDFBuffer, error)) Option {
	return func(uc *NotebookUsecase) {
		uc.pdfRenderer = renderer
		uc.newPDFBuffer = newBuffer
		uc.pdfSlot = make(chan struct{}, 1)
	}
}

// ExportPDF готовит последний сохранённый снимок блокнота id для посетителя visitor.
// Занятый или отключённый конвертер возвращает ErrPDFUnavailable после проверки доступа.
// Лимит размера возвращает domain.ErrTooLarge. Слот освобождается до чтения Body.
func (uc *NotebookUsecase) ExportPDF(ctx context.Context, id, visitor int64) (*PreparedPDF, error) {
	ctx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	if err := uc.CheckRead(ctx, id, visitor); err != nil {
		return nil, err
	}
	if uc.pdfRenderer == nil || uc.newPDFBuffer == nil {
		return nil, ErrPDFUnavailable
	}
	select {
	case uc.pdfSlot <- struct{}{}:
		defer func() { <-uc.pdfSlot }()
	default:
		return nil, ErrPDFUnavailable
	}

	input, err := uc.newPDFBuffer()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	in := exportLimitWriter{writer: input, remaining: pdfInputLimit}
	name, _, err := uc.Export(ctx, id, visitor, &in)
	if err != nil {
		return nil, err
	}

	output, err := uc.newPDFBuffer()
	if err != nil {
		return nil, err
	}
	keepOutput := false
	defer func() {
		if !keepOutput {
			_ = output.Close()
		}
	}()
	digest := sha256.New()
	out := exportLimitWriter{writer: io.MultiWriter(output, digest), remaining: pdfOutputLimit}
	size := int64(pdfInputLimit) - in.remaining
	if err := uc.pdfRenderer.Render(ctx, name, io.NewSectionReader(input, 0, size), size, &out); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var signature [5]byte
	if _, err := output.ReadAt(signature[:], 0); err != nil || string(signature[:]) != "%PDF-" {
		return nil, errors.New("converter did not return a PDF")
	}

	size = int64(pdfOutputLimit) - out.remaining
	keepOutput = true
	return &PreparedPDF{
		Name: name, Size: size, Digest: digest.Sum(nil),
		Body: &pdfBody{Reader: io.NewSectionReader(output, 0, size), Closer: output},
	}, nil
}

// pdfBody читает готовый PDF и освобождает его буфер при закрытии.
type pdfBody struct {
	io.Reader
	io.Closer
}

// exportLimitWriter ограничивает объём записи во временный файл.
type exportLimitWriter struct {
	writer    io.Writer
	remaining int64
}

// Write отклоняет запись, которая превысит остаток лимита.
func (w *exportLimitWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, domain.ErrTooLarge
	}
	n, err := w.writer.Write(data)
	w.remaining -= int64(n)
	return n, err
}
