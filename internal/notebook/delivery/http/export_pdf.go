package delivery

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
)

type pdfExporter interface {
	ExportPDF(context.Context, int64, int64) (*usecase.PreparedPDF, error)
}

func (h *Handler) exportPDF(w http.ResponseWriter, r *http.Request, id int64) {
	svc, ok := h.uc.(pdfExporter)
	if !ok {
		pdfError(w, r, usecase.ErrPDFUnavailable)
		return
	}
	file, err := svc.ExportPDF(r.Context(), id, userID(r.Context()))
	if err != nil {
		pdfError(w, r, err)
		return
	}
	defer file.Body.Close()
	sendExport(w, r, file.Body, file.Size, file.Name+".pdf", "application/pdf", file.Digest)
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
