package httptransport

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/security"
	usersecurity "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/adapters/security"
	userdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/delivery/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/usecase"
	"go.uber.org/mock/gomock"
)

type routerFixture struct {
	handler   http.Handler
	users     *MockUserUsecase
	notebooks *MockNotebookUsecase
	access    string
}

func newRouterFixture(t *testing.T) routerFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := routerFixture{users: NewMockUserUsecase(ctrl), notebooks: NewMockNotebookUsecase(ctrl)}
	tokens := usersecurity.NewAccessToken([]byte("jwt-test-secret"), time.Hour)
	var err error
	f.access, err = tokens.Issue(testClaims(1))
	if err != nil {
		t.Fatal(err)
	}
	f.handler, err = newServiceRouterFixture(serviceRouterHandlers{UserHandler: userdelivery.NewHandler(f.users), NotebookHandler: notebookdelivery.NewHandler(f.notebooks)}, tokens, allowSessions{}, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// testSessionVerifier связывает тестовый JWT и хранилище с портом Workspace.
type testSessionVerifier struct {
	tokens   security.TokenParser
	sessions security.AccessSessions
}

// Verify возвращает подтверждённого пользователя либо ошибку проверки сессии.
func (v testSessionVerifier) Verify(ctx context.Context, token string) (authn.Principal, error) {
	claims, err := v.tokens.Parse(token)
	if err != nil {
		return authn.Principal{}, authn.ErrInvalidSession
	}
	if err = v.sessions.ValidateAccess(ctx, claims); err != nil {
		if errors.Is(err, usecase.ErrInvalidSession) {
			return authn.Principal{}, authn.ErrInvalidSession
		}
		return authn.Principal{}, err
	}
	return authn.Principal{UserID: claims.UserID, SessionID: claims.SessionID, Version: uint64(claims.Version)}, nil
}

// newWorkspaceTestRouter заполняет зависимости, которые не используются в конкретном тесте.
func newWorkspaceTestRouter(handlers WorkspaceHandlers, tokens security.TokenParser, sessions security.AccessSessions, key string) (http.Handler, error) {
	if handlers.NotebookHandler == nil {
		handlers.NotebookHandler = notebookdelivery.NewHandler(nil)
	}
	if handlers.RuntimeHandler == nil {
		handlers.RuntimeHandler = runtimedelivery.NewHandler(nil)
	}
	return NewWorkspaceRouter(handlers, testSessionVerifier{tokens: tokens, sessions: sessions}, key, nil)
}

type serviceRouterHandlers struct {
	UserHandler     *userdelivery.Handler
	NotebookHandler *notebookdelivery.Handler
}

// newServiceRouterFixture направляет запросы тестов в штатный маршрутизатор владельца.
func newServiceRouterFixture(handlers serviceRouterHandlers, tokens security.TokenParser, sessions security.AccessSessions, key string) (http.Handler, error) {
	identity, err := userdelivery.NewIdentityRouter(handlers.UserHandler, tokens, sessions, key)
	if err != nil {
		return nil, err
	}
	if handlers.NotebookHandler == nil {
		return identity, nil
	}
	workspace, err := newWorkspaceTestRouter(WorkspaceHandlers{NotebookHandler: handlers.NotebookHandler}, tokens, sessions, key)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, BaseURL+"/notebooks") || strings.HasPrefix(r.URL.Path, BaseURL+"/shared/") {
			workspace.ServeHTTP(w, r)
			return
		}
		identity.ServeHTTP(w, r)
	}), nil
}
