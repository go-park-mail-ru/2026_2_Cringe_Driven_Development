package main

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

const requestTimeout = 3 * time.Second

// applicationHandler ограничивает время обработки запроса и при необходимости
// считает HTTP-запросы на входе. Запросы метрик из счётчика исключены.
func applicationHandler(next http.Handler, metrics bool) http.Handler {
	var requests atomic.Uint64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if metrics {
			if r.Method == http.MethodGet && r.URL.Path == "/metrics" {
				w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
				_, _ = fmt.Fprintf(w, "# TYPE api_http_requests_total counter\napi_http_requests_total %d\n", requests.Load())
				return
			}
			requests.Add(1)
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
