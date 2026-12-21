// Package mcphttp реализует транспорт Streamable HTTP и OAuth-маршруты MCP.
package mcphttp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
)

// ProtocolVersion фиксирует ревизию MCP для Streamable HTTP.
const ProtocolVersion = "2025-11-25"

// Authorization задаёт машинные операции OAuth.
type Authorization interface {
	Authenticate(context.Context, string) (oauth.Grant, error)
	Exchange(context.Context, oauth.TokenRequest) (oauth.Token, error)
}

// Tools предоставляет каталог и выполнение инструментов.
type Tools interface {
	List() []mcp.Definition
	Call(context.Context, oauth.Grant, string, json.RawMessage) (mcp.Result, error)
}

type handler struct {
	config        oauth.Config
	auth          Authorization
	tools         Tools
	logger        *slog.Logger
	serverVersion string
}

// NewHandler обслуживает только точные машинные маршруты MCP и OAuth.
func NewHandler(config oauth.Config, auth Authorization, tools Tools, logger *slog.Logger, serverVersion string) http.Handler {
	h := &handler{config, auth, tools, logger, serverVersion}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", h.serveMCP)
	mux.HandleFunc("POST /oauth/token", h.token)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", h.protectedMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", h.authorizationMetadata)
	return mux
}

func (h *handler) serveMCP(w http.ResponseWriter, r *http.Request) {
	started := startAudit(r.Context(), h.logger)
	defer started.finish()
	w.Header().Set("Cache-Control", "no-store")
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || len(origins) == 1 && origins[0] != h.config.Origin {
		started.result = "origin_denied"
		w.WriteHeader(http.StatusForbidden)
		return
	}
	raw := bearer(r.Header.Values("Authorization"))
	if raw == "" {
		started.result = "authentication_required"
		h.challenge(w, false)
		return
	}
	grant, err := h.auth.Authenticate(r.Context(), raw)
	if errors.Is(err, oauth.ErrInvalidToken) {
		started.result = "invalid_token"
		h.challenge(w, true)
		return
	}
	if err != nil {
		started.result = "authentication_unavailable"
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	started.grant = grant
	if r.Method != http.MethodPost {
		started.result = "method_not_allowed"
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		started.result = "unsupported_media_type"
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcp.BodyLimit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		started.result = "request_too_large"
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		started.result = "invalid_body"
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	request, failure := decodeRequest(body)
	if failure != nil {
		started.result = "invalid_request"
		writeRPC(w, response{ID: request.ID, Error: failure})
		return
	}
	versions := r.Header.Values("MCP-Protocol-Version")
	if request.Method != "initialize" && (len(versions) > 1 || len(versions) == 1 && versions[0] != ProtocolVersion) {
		started.result = "unsupported_protocol_version"
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.dispatch(w, r, request, started)
}

func bearer(values []string) string {
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.ContainsAny(token, " \t\r\n,") {
		return ""
	}
	return token
}

func (h *handler) challenge(w http.ResponseWriter, invalid bool) {
	value := `Bearer resource_metadata="` + h.config.Origin + `/.well-known/oauth-protected-resource/mcp"`
	if invalid {
		value += `, error="invalid_token"`
	}
	w.Header().Set("WWW-Authenticate", value)
	w.WriteHeader(http.StatusUnauthorized)
}

func scopes() []string { return strings.Fields((oauth.Read | oauth.Edit | oauth.Run).String()) }

func (h *handler) protectedMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource": h.config.Resource(), "authorization_servers": []string{h.config.Origin},
		"scopes_supported": scopes(), "bearer_methods_supported": []string{"header"},
	})
}

func (h *handler) authorizationMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer": h.config.Origin, "authorization_endpoint": h.config.Origin + "/oauth/authorize",
		"token_endpoint": h.config.Origin + "/oauth/token", "response_types_supported": []string{"code"},
		"grant_types_supported": []string{"authorization_code"}, "code_challenge_methods_supported": []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"}, "scopes_supported": scopes(),
		"authorization_response_iss_parameter_supported": true,
	})
}

func (h *handler) token(w http.ResponseWriter, r *http.Request) {
	started := startAudit(r.Context(), h.logger)
	started.operation = "oauth.token"
	defer started.finish()
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err != nil || mediaType != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" ||
		len(r.Header.Values("Authorization")) != 0 || r.ParseForm() != nil || !oauth.UniqueValues(r.PostForm) {
		started.result = "invalid_request"
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": started.result})
		return
	}
	form := r.PostForm
	if form.Has("client_secret") || form.Has("resource") && form.Get("resource") == "" {
		started.result = "invalid_request"
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": started.result})
		return
	}
	if form.Get("grant_type") != "authorization_code" {
		started.result = "unsupported_grant_type"
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": started.result})
		return
	}
	token, err := h.auth.Exchange(r.Context(), oauth.TokenRequest{Code: form.Get("code"), ClientID: form.Get("client_id"),
		RedirectURI: form.Get("redirect_uri"), Resource: form.Get("resource"), Verifier: form.Get("code_verifier")})
	if oauth.IsClientError(err) {
		started.result = "invalid_grant"
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": started.result})
		return
	}
	if err != nil {
		started.result = "server_error"
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": started.result})
		return
	}
	started.result = "ok"
	started.grant = token.Grant
	writeJSON(w, http.StatusOK, token)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
