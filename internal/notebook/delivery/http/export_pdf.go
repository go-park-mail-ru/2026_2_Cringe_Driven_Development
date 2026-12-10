package delivery

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
)

const (
	pdfInputLimit  = 16 << 20
	pdfOutputLimit = 32 << 20
	pdfTimeout     = 20 * time.Second
)

type pdfRenderer interface {
	Render(ctx context.Context, title string, input io.Reader, size int64, output io.Writer) error
}

// WithPDFExport подключает конвертер и выделяет один слот подготовки PDF.
func (h *Handler) WithPDFExport(renderer pdfRenderer) *Handler {
	h.pdfRenderer = renderer
	h.pdfSlot = make(chan struct{}, 1)
	return h
}

func (h *Handler) exportPDF(w http.ResponseWriter, r *http.Request, id int64, svc notebookExporter) {
	ctx, cancel := context.WithTimeout(r.Context(), pdfTimeout)
	defer cancel()
	visitor := userID(ctx)
	if err := h.uc.CheckRead(ctx, id, visitor); err != nil {
		pdfError(w, r, err)
		return
	}
	if h.pdfRenderer == nil {
		pdfError(w, r, usecase.ErrPDFUnavailable)
		return
	}
	select {
	case h.pdfSlot <- struct{}{}:
		defer func() { <-h.pdfSlot }()
	default:
		pdfError(w, r, usecase.ErrPDFUnavailable)
		return
	}

	if err := h.preparePDF(ctx, w, r, svc, id, visitor); err != nil {
		pdfError(w, r, err)
	}
}

func (h *Handler) preparePDF(ctx context.Context, w http.ResponseWriter, r *http.Request, svc notebookExporter, id, visitor int64) error {
	input, err := os.CreateTemp("", "cellestial-pdf-input-*")
	if err != nil {
		return err
	}
	defer func() { _ = input.Close(); _ = os.Remove(input.Name()) }()
	in := exportLimitWriter{writer: input, remaining: pdfInputLimit}
	name, _, err := svc.Export(ctx, id, visitor, &in)
	if err != nil {
		return err
	}
	size := int64(pdfInputLimit) - in.remaining
	output, err := os.CreateTemp("", "cellestial-pdf-output-*")
	if err != nil {
		return err
	}
	defer func() { _ = output.Close(); _ = os.Remove(output.Name()) }()
	digest := sha256.New()
	out := exportLimitWriter{writer: io.MultiWriter(output, digest), remaining: pdfOutputLimit}
	if err = h.pdfRenderer.Render(ctx, name, io.NewSectionReader(input, 0, size), size, &out); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var signature [5]byte
	if _, err := output.ReadAt(signature[:], 0); err != nil || string(signature[:]) != "%PDF-" {
		return errors.New("converter did not return a PDF")
	}
	size = int64(pdfOutputLimit) - out.remaining
	sendExport(w, r, io.NewSectionReader(output, 0, size), size, name+".pdf", "application/pdf", digest.Sum(nil))
	return nil
}

func pdfError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil && errors.Is(r.Context().Err(), context.Canceled):
		return
	case errors.Is(err, usecase.ErrNotebookNotFound):
		httperr.Write(w, http.StatusNotFound, api.ErrorCodeNotFound, "notebook not found")
	case errors.Is(err, usecase.ErrPDFUnavailable):
		httperr.Write(w, http.StatusServiceUnavailable, "dependency_unavailable", "PDF converter unavailable")
	default:
		httperr.ResponseError(w, r, err)
	}
}

type exportLimitWriter struct {
	writer    io.Writer
	remaining int64
}

func (w *exportLimitWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		return 0, domain.ErrTooLarge
	}
	n, err := w.writer.Write(data)
	w.remaining -= int64(n)
	return n, err
}
