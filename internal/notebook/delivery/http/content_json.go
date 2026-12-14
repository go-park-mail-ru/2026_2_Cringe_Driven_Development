package delivery

import (
	"net/http"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/mailru/easyjson/jwriter"
)

// notebookContentJSON сохраняет представление содержимого блокнота из OpenAPI.
//
//easyjson:json
type notebookContentJSON api.NotebookContent

// VisitGetNotebookContentResponse записывает успешный ответ для владельца блокнота.
func (body notebookContentJSON) VisitGetNotebookContentResponse(w http.ResponseWriter) error {
	return body.writeResponse(w)
}

// VisitGetSharedNotebookContentResponse записывает успешный ответ для общей ссылки.
func (body notebookContentJSON) VisitGetSharedNotebookContentResponse(w http.ResponseWriter) error {
	return body.writeResponse(w)
}

// writeResponse кодирует снимок до отправки статуса и заголовков.
func (body notebookContentJSON) writeResponse(w http.ResponseWriter) error {
	var writer jwriter.Writer
	body.MarshalEasyJSON(&writer)
	writer.RawByte('\n')
	data, err := writer.BuildBytes()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", *noStore())
	w.Header().Set("ETag", *quotedETag(body.Hash))
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(data)
	return err
}
