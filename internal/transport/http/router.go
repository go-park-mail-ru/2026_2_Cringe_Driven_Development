// Package httptransport собирает HTTP-конвейер приложения.
package httptransport

import (
	"net/http"
	"net/url"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
	"github.com/gorilla/mux"
)

const BaseURL = "/api/v1"

// decodePathVariables согласует encoded routing с generated ValueIsUnescaped.
// Каждый параметр декодируется ровно один раз, включая IDs с %2F и %252F.
func decodePathVariables(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vars := mux.Vars(r)
		for key, value := range vars {
			decoded, err := url.PathUnescape(value)
			if err != nil {
				httperr.Write(w, http.StatusBadRequest, api.ErrorCodeValidationError, "invalid path parameter")
				return
			}
			vars[key] = decoded
		}
		next.ServeHTTP(w, r)
	})
}
