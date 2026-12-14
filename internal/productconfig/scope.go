package productconfig

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
)

const (
	// ScopePath возвращает настройки вызывающего сервиса.
	ScopePath = "/api/v1/onlineconf/scope"
	// FrontendPath возвращает BFF настройки для доставки в браузер.
	FrontendPath = "/api/v1/onlineconf/frontend"
)

// Scope содержит готовые решения и JSON-значения по полным именам.
//
//easyjson:json
type Scope struct {
	Flags   map[string]bool            `json:"flags"`
	Configs map[string]json.RawMessage `json:"configs"`
}

// Flag возвращает решение и признак наличия. Нулевой Scope означает недоступность.
func (s Scope) Flag(name string) (bool, bool, error) {
	if s.Flags == nil || s.Configs == nil {
		return false, false, ErrUnavailable
	}
	if _, ok := s.Configs[name]; ok {
		return false, false, fmt.Errorf("OnlineConf key %q is a config", name)
	}
	value, found := s.Flags[name]
	return value, found, nil
}

// Config возвращает значение и признак наличия. validate проверяет JSON-тип,
// включая допустимость null, и преобразует значение в T.
//
//nolint:ireturn // Тип результата задаёт потребитель конфига.
func Config[T any](s Scope, name string, validate func(json.RawMessage) (T, error)) (T, bool, error) {
	var zero T
	if s.Flags == nil || s.Configs == nil {
		return zero, false, ErrUnavailable
	}
	if _, ok := s.Flags[name]; ok {
		return zero, false, fmt.Errorf("OnlineConf key %q is a flag", name)
	}
	raw, found := s.Configs[name]
	if !found {
		return zero, false, nil
	}
	value, err := validate(raw)
	if err != nil {
		return zero, false, fmt.Errorf("invalid OnlineConf config %q: %w", name, err)
	}
	return value, true, nil
}

// NewScopeReader читает серверное представление для bearer-токена из контекста.
// tlsConfig удостоверяет сервис. header и key задают сервисный ключ, если он нужен.
func NewScopeReader(baseURL, header, key string, tlsConfig *tls.Config, metrics *observability.HTTPClientMetrics) func(context.Context) (Scope, error) {
	read := newReader(baseURL, header, key, tlsConfig, metrics)
	return func(ctx context.Context) (Scope, error) {
		body, err := read(ctx, ScopePath, "get_scope")
		if err != nil {
			return Scope{}, err
		}
		defer body.Close()
		var payload struct {
			Flags   map[string]*bool           `json:"flags"`
			Configs map[string]json.RawMessage `json:"configs"`
		}
		decoder := json.NewDecoder(body)
		if decoder.Decode(&payload) != nil || decoder.Decode(new(any)) != io.EOF || payload.Flags == nil || payload.Configs == nil {
			return Scope{}, ErrUnavailable
		}
		flags := make(map[string]bool, len(payload.Flags))
		for name, value := range payload.Flags {
			if value == nil {
				return Scope{}, ErrUnavailable
			}
			flags[name] = *value
		}
		return Scope{Flags: flags, Configs: payload.Configs}, nil
	}
}
