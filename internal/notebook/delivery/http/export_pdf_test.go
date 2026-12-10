package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/pdf"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/gorilla/mux"
)

type exportNotebooks struct {
	usecase.Repository
	access  error
	payload string
}

func (s exportNotebooks) CheckRead(context.Context, int64, int64) error { return s.access }

func (s exportNotebooks) ExportSnapshot(_ context.Context, _, _ int64, encode func(domain.Document, func(func(domain.Cell) error) error) error) (domain.Notebook, error) {
	if s.access != nil {
		return domain.Notebook{}, s.access
	}
	err := encode(domain.Document{}, nil)
	return domain.Notebook{Name: "Лабораторная", Revision: "revision"}, err
}

func newExportHandler(repo exportNotebooks, renderer pdfTestRenderer) *Handler {
	encode := func(_ context.Context, out io.Writer, _ domain.Document, _ func(func(domain.Cell) error) error) error {
		payload := repo.payload
		if payload == "" {
			payload = `{"nbformat":4}`
		}
		_, err := io.WriteString(out, payload)
		return err
	}
	pdfExport := usecase.WithPDFExport(renderer, func() (usecase.PDFBuffer, error) {
		return pdf.NewTempBuffer()
	})
	return NewHandler(usecase.NewNotebookUsecase(repo, nil, nil, usecase.WithExport(encode), pdfExport))
}

type pdfTestRenderer func(context.Context, string, io.Reader, int64, io.Writer) error

func (f pdfTestRenderer) Render(ctx context.Context, title string, input io.Reader, size int64, output io.Writer) error {
	return f(ctx, title, input, size, output)
}

func exportRequest(h *Handler, query string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	h.ExportNotebook(response, notebookExportRequest(query))
	return response
}

func notebookExportRequest(query string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/notebooks/17/export"+query, nil)
	return mux.SetURLVars(req, map[string]string{"id": "17"})
}

func TestNotebookExportFormats(t *testing.T) {
	h := newExportHandler(exportNotebooks{},
		func(_ context.Context, title string, input io.Reader, size int64, output io.Writer) error {
			data, err := io.ReadAll(input)
			if err != nil || string(data) != `{"nbformat":4}` || size != int64(len(data)) || title != "Лабораторная" {
				t.Fatalf("converter input: title=%q contents=%q size=%d err=%v", title, data, size, err)
			}
			_, err = io.WriteString(output, "%PDF-1.7\n")
			return err
		},
	)
	for _, tt := range []struct {
		query, media, filename, content, etag string
		status                                int
	}{
		{"", "application/x-ipynb+json", "Лабораторная.ipynb", `{"nbformat":4}`, `"revision"`, 200},
		{"?format=ipynb", "application/x-ipynb+json", "Лабораторная.ipynb", `{"nbformat":4}`, `"revision"`, 200},
		{"?format=pdf", "application/pdf", "Лабораторная.pdf", "%PDF-1.7\n", "", 200},
		{query: "?format=", status: 400},
		{query: "?format=html", status: 400},
		{query: "?format=pdf&format=ipynb", status: 400},
	} {
		t.Run(tt.query, func(t *testing.T) {
			res := exportRequest(h, tt.query)
			if res.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", res.Code, tt.status, res.Body)
			}
			if tt.status != 200 {
				return
			}
			_, filename, err := mime.ParseMediaType(res.Header().Get("Content-Disposition"))
			sum := sha256.Sum256([]byte(tt.content))
			digest := "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
			if err != nil || filename["filename"] != tt.filename || res.Body.String() != tt.content ||
				res.Header().Get("Content-Type") != tt.media || res.Header().Get("ETag") != tt.etag ||
				res.Header().Get("Content-Digest") != digest {
				t.Fatalf("headers %v, body %s, error %v", res.Header(), res.Body, err)
			}
		})
	}
}

func TestNotebookExportPDFRejectsOversizeInputBeforeRendering(t *testing.T) {
	h := newExportHandler(exportNotebooks{payload: strings.Repeat("x", (16<<20)+1)},
		func(context.Context, string, io.Reader, int64, io.Writer) error {
			t.Fatal("converter invoked for an oversized snapshot")
			return nil
		},
	)
	res := exportRequest(h, "?format=pdf")
	if res.Code != 413 {
		t.Fatalf("status %d, want 413", res.Code)
	}
}

func TestNotebookExportPDFRejectsConcurrentPreparation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	h := newExportHandler(exportNotebooks{},
		func(ctx context.Context, _ string, _ io.Reader, _ int64, out io.Writer) error {
			close(started)
			select {
			case <-release:
				_, err := io.WriteString(out, "%PDF-1.7")
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- exportRequest(h, "?format=pdf") }()
	select {
	case <-started:
		defer func() {
			close(release)
			<-done
		}()
	case res := <-done:
		t.Fatalf("first request ended before rendering: %d %s", res.Code, res.Body)
	}
	res := exportRequest(h, "?format=pdf")
	if res.Code != 503 || !strings.Contains(res.Body.String(), "dependency_unavailable") {
		t.Fatalf("status %d, body %s", res.Code, res.Body)
	}
}

// slowPDFResponse блокирует передачу тела до сигнала от теста.
type slowPDFResponse struct {
	*httptest.ResponseRecorder
	started chan struct{}
	release chan struct{}
}

// Write имитирует клиента, который ещё не принял первый фрагмент PDF.
func (w *slowPDFResponse) Write(data []byte) (int, error) {
	close(w.started)
	<-w.release
	return w.ResponseRecorder.Write(data)
}

func TestNotebookExportPDFReleasesPreparationSlotBeforeDownload(t *testing.T) {
	h := newExportHandler(exportNotebooks{}, func(_ context.Context, _ string, _ io.Reader, _ int64, out io.Writer) error {
		_, err := io.WriteString(out, "%PDF-1.7")
		return err
	})
	first := &slowPDFResponse{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ExportNotebook(first, notebookExportRequest("?format=pdf"))
	}()
	defer func() {
		close(first.release)
		<-done
	}()
	select {
	case <-first.started:
	case <-done:
		t.Fatalf("first request ended before download: %d %s", first.Code, first.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not start downloading")
	}

	second := exportRequest(h, "?format=pdf")
	if second.Code != http.StatusOK || second.Body.String() != "%PDF-1.7" {
		t.Fatalf("second export: %d %s", second.Code, second.Body)
	}
}

func TestNotebookExportPDFFailures(t *testing.T) {
	for _, tt := range []struct {
		name        string
		access, err error
		status      int
		code        string
	}{
		{"нет доступа по ID", usecase.ErrNotebookNotFound, nil, 404, "not_found"},
		{"лимит", nil, domain.ErrTooLarge, 413, "validation_error"},
		{"дедлайн", nil, context.DeadlineExceeded, 504, "deadline_exceeded"},
		{"сбой", nil, errors.New("private output"), 500, "internal"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newExportHandler(exportNotebooks{access: tt.access},
				func(_ context.Context, _ string, _ io.Reader, _ int64, output io.Writer) error {
					if tt.access != nil {
						t.Fatal("converter invoked for an inaccessible notebook")
					}
					_, _ = io.WriteString(output, "%PDF-partial")
					return tt.err
				},
			)
			res := exportRequest(h, "?format=pdf")
			if res.Code != tt.status || !strings.Contains(res.Body.String(), `"code":"`+tt.code+`"`) ||
				strings.Contains(res.Body.String(), "%PDF-") || strings.Contains(res.Body.String(), "private output") {
				t.Fatalf("status %d, body %s", res.Code, res.Body)
			}
		})
	}
}
