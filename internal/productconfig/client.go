// Package productconfig описывает продуктовый контракт OnlineConf и его HTTP-клиент.
package productconfig

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
)

// Path задаёт адрес продуктового метода OnlineConf.
const Path = "/api/v1/onlineconf/me"

// WorkspaceKeyHeader идентифицирует Workspace отдельным сервисным ключом.
const WorkspaceKeyHeader = "X-Workspace-Key"

// ErrUnavailable означает, что решение OnlineConf недоступно.
var ErrUnavailable = errors.New("OnlineConf unavailable")

// Settings содержит публичные настройки подтверждённой сессии.
type Settings struct {
	MaxCells int  `json:"notebook_max_cells"`
	RunAll   bool `json:"notebook_run_all"`
}

type bearerKey struct{}
type workspaceActorKey struct{}

// WorkspaceActorHeader передаёт подтверждённого Workspace пользователя по mTLS.
const WorkspaceActorHeader = "X-Workspace-Actor"

// WithWorkspaceActor переносит подтверждённый Workspace идентификатор пользователя в OnlineConf.
func WithWorkspaceActor(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, workspaceActorKey{}, userID)
}

// WithBearer сохраняет проверенный токен для запроса настроек той же сессии.
func WithBearer(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, bearerKey{}, token)
}

// NewReader создаёт клиент для чтения настроек в контексте текущей сессии.
// baseURL задаёт внутренний адрес OnlineConf, key идентифицирует Workspace.
// tlsConfig задаёт mTLS-удостоверение Workspace для https-адреса; nil — системные настройки.
// metrics измеряет HTTP-вызовы зависимости.
func NewReader(baseURL, key string, tlsConfig *tls.Config, metrics *observability.HTTPClientMetrics) func(context.Context) (Settings, error) {
	read := newReader(baseURL, WorkspaceKeyHeader, key, tlsConfig, metrics)
	return func(ctx context.Context) (Settings, error) {
		body, err := read(ctx, Path, "get_settings")
		if err != nil {
			return Settings{}, err
		}
		defer body.Close()
		var result struct {
			MaxCells *int  `json:"notebook_max_cells"`
			RunAll   *bool `json:"notebook_run_all"`
		}
		raw, err := io.ReadAll(io.LimitReader(body, 4097))
		if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &result) != nil || result.MaxCells == nil || result.RunAll == nil {
			return Settings{}, ErrUnavailable
		}
		return Settings{MaxCells: *result.MaxCells, RunAll: *result.RunAll}, nil
	}
}

// newReader создаёт HTTP-транспорт с сервисным удостоверением и таймаутом.
func newReader(baseURL, header, key string, tlsConfig *tls.Config, metrics *observability.HTTPClientMetrics) func(context.Context, string, string) (io.ReadCloser, error) {
	client := &http.Client{
		Transport:     &http.Transport{TLSClientConfig: tlsConfig, ForceAttemptHTTP2: true},
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, path, operation string) (io.ReadCloser, error) {
		token, _ := ctx.Value(bearerKey{}).(string)
		actor, _ := ctx.Value(workspaceActorKey{}).(int64)
		workspaceActor := token == "" && actor > 0 && header == WorkspaceKeyHeader && path == ScopePath && tlsConfig != nil
		if token == "" && !workspaceActor || baseURL == "" || header != "" && key == "" {
			return nil, ErrUnavailable
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
		if err != nil {
			return nil, ErrUnavailable
		}
		if workspaceActor {
			if req.URL.Scheme != "https" {
				return nil, ErrUnavailable
			}
			req.Header.Set(WorkspaceActorHeader, strconv.FormatInt(actor, 10))
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if header != "" {
			req.Header.Set(header, key)
		}
		if id := observability.RequestID(ctx); id != "" {
			req.Header.Set("X-Request-ID", id)
		}
		resp, err := metrics.Measure("onlineconf", func(*http.Request) string { return operation }, client.Do, req)
		if err != nil {
			return nil, ErrUnavailable
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, ErrUnavailable
		}
		return resp.Body, nil
	}
}
