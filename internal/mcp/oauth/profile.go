// Package oauth реализует профиль авторизации внешнего клиента Cellestial.
package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/url"
	"strings"
)

// Ошибки профиля преобразуются HTTP-слоем в коды OAuth.
var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrInvalidScope   = errors.New("invalid_scope")
	ErrInvalidGrant   = errors.New("invalid_grant")
	ErrInvalidToken   = errors.New("invalid_token")
	ErrAccessDenied   = errors.New("access_denied")
	ErrNotFound       = errors.New("not found")
)

// Scope кодирует разрешения одной выдачи.
type Scope uint8

const (
	Read Scope = 1 << iota
	Edit
	Run
)

// String возвращает имена разрешений в порядке объявления.
func (s Scope) String() string {
	var result []string
	for _, item := range []struct {
		bit  Scope
		name string
	}{{Read, "notebook:read"}, {Edit, "notebook:edit"}, {Run, "notebook:run"}} {
		if s&item.bit != 0 {
			result = append(result, item.name)
		}
	}
	return strings.Join(result, " ")
}

// Config задаёт канонический HTTPS origin и единственного публичного клиента.
type Config struct {
	Origin, ClientID, ClientName, RedirectURI string
}

// Validate проверяет абсолютный HTTPS origin и точный loopback callback.
func (c Config) Validate() error {
	origin, err := url.Parse(c.Origin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.Path != "" || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || strings.Contains(c.Origin, "#") {
		return errors.New("invalid MCP public origin")
	}
	callback, err := url.Parse(c.RedirectURI)
	if err != nil || callback.Scheme != "http" || callback.User != nil || callback.RawQuery != "" || callback.ForceQuery || callback.Fragment != "" || callback.Port() == "" || callback.Path == "" || strings.Contains(c.RedirectURI, "#") {
		return errors.New("invalid MCP redirect URI")
	}
	ip := net.ParseIP(callback.Hostname())
	if ip == nil || !ip.IsLoopback() || strings.TrimSpace(c.ClientID) == "" || strings.TrimSpace(c.ClientName) == "" {
		return errors.New("invalid MCP OAuth client")
	}
	return nil
}

// Resource возвращает URI защищаемого MCP endpoint.
func (c Config) Resource() string { return c.Origin + "/mcp" }

// AuthorizationRequest содержит параметры проверенного запроса согласия.
type AuthorizationRequest struct {
	ClientID, RedirectURI, State, Resource, Challenge string
	Scope                                             Scope
}

// UniqueValues отклоняет повторяющиеся параметры.
func UniqueValues(values url.Values) bool {
	for _, v := range values {
		if len(v) != 1 {
			return false
		}
	}
	return true
}

// ParseAuthorization проверяет один запрос Authorization Code с PKCE S256.
func (c Config) ParseAuthorization(values url.Values) (AuthorizationRequest, error) {
	r := AuthorizationRequest{
		ClientID: values.Get("client_id"), RedirectURI: values.Get("redirect_uri"), State: values.Get("state"),
		Resource: values.Get("resource"), Challenge: values.Get("code_challenge"),
	}
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(r.Challenge)
	if !UniqueValues(values) || r.ClientID != c.ClientID || r.RedirectURI != c.RedirectURI ||
		r.State == "" || len(r.State) > 1024 || r.Resource != c.Resource() || values.Get("response_type") != "code" ||
		values.Get("code_challenge_method") != "S256" || len(r.Challenge) != 43 || err != nil || len(challenge) != sha256.Size {
		return AuthorizationRequest{}, ErrInvalidRequest
	}
	if !values.Has("scope") {
		r.Scope = Read | Edit | Run
		return r, nil
	}
	for name := range strings.FieldsSeq(values.Get("scope")) {
		switch name {
		case "notebook:read":
			r.Scope |= Read
		case "notebook:edit":
			r.Scope |= Edit
		case "notebook:run":
			r.Scope |= Run
		default:
			return AuthorizationRequest{}, ErrInvalidScope
		}
	}
	if r.Scope&Read == 0 {
		return AuthorizationRequest{}, ErrInvalidScope
	}
	return r, nil
}

func checkVerifier(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	for _, c := range verifier {
		valid := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)
		if !valid {
			return false
		}
	}
	hash := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(hash[:])), []byte(challenge)) == 1
}
