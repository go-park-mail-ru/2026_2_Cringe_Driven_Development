package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestApplicationHandler(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("request has no deadline")
		}
		http.NotFound(w, r)
	})
	handler := applicationHandler(next, true)
	for range 2 {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/missing", nil))
	}
	for range 2 {
		metrics := httptest.NewRecorder()
		handler.ServeHTTP(metrics, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		body, err := io.ReadAll(metrics.Result().Body)
		if err != nil || !strings.Contains(string(body), "api_http_requests_total 2\n") {
			t.Fatalf("metrics should count all requests except scrapes, got %q", body)
		}
	}
	disabled := httptest.NewRecorder()
	applicationHandler(next, false).ServeHTTP(disabled, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if disabled.Code != http.StatusNotFound {
		t.Fatal("metrics must be opt-in")
	}
}
