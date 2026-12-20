package httptransport

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	notebookcursor "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	notebook "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebookusecase "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	usersecurity "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/adapters/security"
	"go.uber.org/mock/gomock"
)

func TestOversizedRequestIsRejectedBeforeUsecase(t *testing.T) {
	for _, length := range []int64{-1, 600000} {
		f := newRouterFixture(t)
		req := routerRequest(http.MethodPost, BaseURL+"/notebooks", "test-key", f.access)
		req.Body = io.NopCloser(strings.NewReader(`{"name":"` + strings.Repeat("x", 600000) + `"}`))
		req.ContentLength = length
		rec := serveRouter(f.handler, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("length=%d: status=%d body=%s", length, rec.Code, rec.Body)
		}
	}
}

func TestOversizedSourceReturns413WithoutStorage(t *testing.T) {
	for _, source := range []string{strings.Repeat("x", notebook.MaxSourceBytes+1), strings.Repeat("я", notebook.MaxSourceBytes/2+1)} {
		for _, method := range []string{http.MethodPost, http.MethodPatch} {
			ctrl := gomock.NewController(t)
			uc := notebookusecase.NewNotebookUsecase(NewMockRepository(ctrl), notebookusecase.NoActiveSessions{}, notebookcursor.New([]byte("list-test-key")))
			tokens := usersecurity.NewAccessToken([]byte("source-test"), time.Hour)
			access, err := tokens.Issue(testClaims(1))
			if err != nil {
				t.Fatal(err)
			}
			handler, err := newWorkspaceTestRouter(WorkspaceHandlers{NotebookHandler: notebookdelivery.NewHandler(uc)}, tokens, allowSessions{}, "test-key")
			if err != nil {
				t.Fatal(err)
			}
			path := BaseURL + "/notebooks/1/content/cells"
			body := `{"kind":"code","source":` + strconv.Quote(source) + `}`
			if method == http.MethodPatch {
				path += "/cell"
				body = `{"source":` + strconv.Quote(source) + `}`
			}
			req := routerRequest(method, path, "test-key", access)
			req.Header.Set("If-Match", `"hash"`)
			req.Body = io.NopCloser(strings.NewReader(body))
			req.ContentLength = int64(len(body))
			rec := serveRouter(handler, req)
			if rec.Code != 413 {
				t.Fatalf("%s source bytes=%d status=%d body=%s", method, len(source), rec.Code, rec.Body)
			}
		}
	}
}

func TestIdentityBodyLimitRejectsOversizedAuthRequests(t *testing.T) {
	for _, path := range []string{"/auth/register", "/auth/login", "/auth/refresh", "/auth/logout"} {
		f := newRouterFixture(t)
		req := routerRequest(http.MethodPost, BaseURL+path, "test-key", f.access)
		body := "{" + strings.Repeat(" ", 600000)
		req.Body = io.NopCloser(strings.NewReader(body))
		req.ContentLength = int64(len(body))
		rec := serveRouter(f.handler, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status=%d want 413", path, rec.Code)
		}
	}
}

func TestCellSourceAtByteLimitWithMaxJSONEscaping(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		t.Run(method, func(t *testing.T) {
			repo := NewMockRepository(gomock.NewController(t))
			uc := notebookusecase.NewNotebookUsecase(repo, notebookusecase.NoActiveSessions{}, nil)
			tokens := usersecurity.NewAccessToken([]byte("source-boundary-test"), time.Hour)
			access, err := tokens.Issue(testClaims(1))
			if err != nil {
				t.Fatal(err)
			}
			handler, err := newWorkspaceTestRouter(WorkspaceHandlers{NotebookHandler: notebookdelivery.NewHandler(uc)}, tokens, allowSessions{}, "test-key")
			if err != nil {
				t.Fatal(err)
			}
			suffix, kind, status := "", `"kind":"code",`, 201
			if method == http.MethodPatch {
				suffix, kind, status = "/cell", "", 200
			}
			repo.EXPECT().Apply(gomock.Any(), int64(1), int64(1), "hash", gomock.Any()).DoAndReturn(
				func(_ context.Context, _, _ int64, _ string, op notebookusecase.Operation) (notebookusecase.Change, error) {
					if op.Source != strings.Repeat("\x01", notebook.MaxSourceBytes) {
						t.Fatal("исходный текст после декодирования изменился")
					}
					return notebookusecase.Change{Hash: "next", Cell: notebook.Cell{ID: "cell", Kind: notebook.CellKindCode}}, nil
				})
			req := routerRequest(method, BaseURL+"/notebooks/1/content/cells"+suffix, "test-key", access)
			req.Header.Set("If-Match", `"hash"`)
			req.Body = io.NopCloser(strings.NewReader(`{` + kind + `"source":"` + strings.Repeat(`\u0001`, notebook.MaxSourceBytes) + `"}`))
			if rec := serveRouter(handler, req); rec.Code != status {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
}
