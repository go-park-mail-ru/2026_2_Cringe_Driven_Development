package pdf

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestRenderRequestAndStatuses(t *testing.T) {
	for _, tt := range []struct {
		status int
		err    error
	}{
		{200, nil},
		{413, domain.ErrTooLarge},
		{503, usecase.ErrPDFUnavailable},
		{504, context.DeadlineExceeded},
	} {
		input := `{"nbformat":4}`
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			got, _ := io.ReadAll(req.Body)
			title, _ := base64.RawURLEncoding.DecodeString(req.Header.Get("X-Notebook-Title"))
			if req.Method != "POST" || req.URL.Path != "/render" || req.ContentLength != int64(len(input)) ||
				string(got) != input || string(title) != "Лабораторная" {
				t.Fatalf("unexpected request %s %s: %q, name %q", req.Method, req.URL, got, title)
			}
			return &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader("%PDF-1.7")),
				Header: http.Header{"Content-Type": {"application/pdf"}}}, nil
		})
		r := &Renderer{client: &http.Client{Transport: transport}}
		var output strings.Builder
		err := r.Render(t.Context(), "Лабораторная", strings.NewReader(input), int64(len(input)), &output)
		if !errors.Is(err, tt.err) {
			t.Errorf("status %d: error %v, want %v", tt.status, err, tt.err)
		}
		if tt.status == 200 && output.String() != "%PDF-1.7" || tt.status != 200 && output.Len() != 0 {
			t.Errorf("status %d: unexpected output %q", tt.status, output.String())
		}
	}
}
