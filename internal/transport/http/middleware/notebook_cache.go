package middleware

import (
	"net/http"
	"strings"
)

// NotebookCachePolicy запрещает кэшировать содержимое и права, включая ошибки
// до delivery (например, отказ S2S или аутентификации).
func NotebookCachePolicy(prefix string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if commentRoute(r, prefix) || strings.HasPrefix(r.URL.Path, prefix+"/shared/") {
				w.Header().Set("Cache-Control", "no-store")
			}
			if strings.HasPrefix(r.URL.Path, prefix+"/notebooks/") {
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/notebooks/"), "/")
				read := r.Method == http.MethodGet && (len(parts) == 1 || (len(parts) == 2 && (parts[1] == "content" || parts[1] == "export" || parts[1] == "sharing")))
				sharing := len(parts) == 2 && (parts[1] == "sharing" || parts[1] == "public-link")
				events := r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "events"
				if read || sharing || events {
					w.Header().Set("Cache-Control", "no-store")
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
