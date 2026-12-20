package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
)

const MaxRequestBodyBytes = 512 * 1024

// BodyLimit проверяет поток до JSON-декодера и OpenAPI-валидации,
// включая запросы без Content-Length и с chunked encoding.
func BodyLimit(next http.Handler, maxSourceBytes int, prefix string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Body == nil || (r.Method == http.MethodPost && r.URL.Path == prefix+"/import") {
			next.ServeHTTP(w, r)
			return
		}
		limit := MaxRequestBodyBytes
		if cellSourceRequest(r, prefix) {
			// Один байт source может занять шесть байт в JSON (\uXXXX).
			limit = 6*maxSourceBytes + MaxRequestBodyBytes
		}
		if r.ContentLength > int64(limit) {
			httperr.Write(w, http.StatusRequestEntityTooLarge, api.ValidationError, "request body too large")
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
		_ = r.Body.Close()
		if err != nil {
			httperr.RequestError(w, r, err)
			return
		}
		// Ограничение decoded UTF-8 source проверяется до OpenAPI, где
		// maxLength измеряется в символах, а не в байтах.
		var body struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(data, &body) == nil && len(body.Source) > maxSourceBytes {
			httperr.Write(w, http.StatusRequestEntityTooLarge, api.ValidationError, "cell source too large")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		next.ServeHTTP(w, r)
	})
}

// cellSourceRequest находит только создание и редактирование исходника ячейки.
func cellSourceRequest(r *http.Request, prefix string) bool {
	_, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/")
	if !ok {
		return false
	}
	if r.Method == http.MethodPost {
		return rest == "content/cells"
	}
	cellID, ok := strings.CutPrefix(rest, "content/cells/")
	return r.Method == http.MethodPatch && ok && cellID != "" && !strings.Contains(cellID, "/")
}
