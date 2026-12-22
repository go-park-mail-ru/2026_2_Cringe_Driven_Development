package onlineconf

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
)

// TestScopedSettings проверяет границы скоупов и решения для двух сессий.
func TestScopedSettings(t *testing.T) {
	view := ProductView{entries: map[string]SnapshotEntry{
		"frontend.new_flag": {Scope: "frontend", Type: "flag", Data: map[string]json.RawMessage{
			"enabled": json.RawMessage("true"), "rollout_percent": json.RawMessage("0"),
			"include_users": json.RawMessage(`[{"id":1}]`), "exclude_users": json.RawMessage("[]"),
		}},
	}}
	for _, scope := range []string{"identity", "workspace", "bff", "frontend"} {
		view.entries[scope+".new_config"] = SnapshotEntry{Scope: scope, Type: "config", Data: map[string]json.RawMessage{"value": json.RawMessage("null")}}
	}
	handler := newRouter(nil, http.NewServeMux(), "bff", http.NotFoundHandler(),
		scopedHandler(productSessions{}, func(context.Context) (ProductView, error) { return view, nil }, "bff", "workspace"))
	for _, tc := range []struct {
		path, peer, header, key, token string
		code                           int
		body                           string
	}{
		{productconfig.ScopePath, "identity", "", "", "a", 200, `{"flags":{},"configs":{"identity.new_config":null}}`},
		{productconfig.ScopePath, "workspace", "X-Workspace-Key", "workspace", "a", 200, `{"flags":{},"configs":{"workspace.new_config":null}}`},
		{productconfig.ScopePath, "bff", "X-BFF-Key", "bff", "a", 200, `{"flags":{},"configs":{"bff.new_config":null}}`},
		{productconfig.FrontendPath, "bff", "X-BFF-Key", "bff", "a", 200, `{"flags":{"frontend.new_flag":true},"configs":{"frontend.new_config":null}}`},
		{productconfig.FrontendPath, "bff", "X-BFF-Key", "bff", "b", 200, `{"flags":{"frontend.new_flag":false},"configs":{"frontend.new_config":null}}`},
		{productconfig.FrontendPath, "workspace", "X-BFF-Key", "bff", "a", 403, ""},
		{productconfig.ScopePath, "workspace", "X-BFF-Key", "bff", "a", 403, ""},
		{productconfig.ScopePath, "", "X-BFF-Key", "bff", "a", 403, ""},
		{productconfig.ScopePath, "identity", "", "", "invalid", 401, ""},
	} {
		req := httptest.NewRequest("GET", tc.path+"?scope=frontend&user_id=1", nil)
		if tc.peer != "" {
			req.TLS = testConsumerTLS(tc.peer)
		}
		if tc.header != "" {
			req.Header.Set(tc.header, tc.key)
		}
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.code || (tc.body != "" && w.Body.String() != tc.body+"\n") {
			t.Fatalf("%s %s: %d %s", tc.peer, tc.path, w.Code, w.Body.String())
		}
	}
}

// testConsumerTLS моделирует TLS-состояние после проверки сертификата.
func testConsumerTLS(scope string) *tls.ConnectionState {
	cert := &x509.Certificate{DNSNames: []string{scope + ".internal.cellestial.ru"}}
	return &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}, PeerCertificates: []*x509.Certificate{cert}}
}

// TestWorkspaceActorNeedsMTLSAndKey проверяет доверенную границу запроса флага для MCP.
func TestWorkspaceActorNeedsMTLSAndKey(t *testing.T) {
	view := ProductView{entries: map[string]SnapshotEntry{
		"workspace.notebook_run_all": {Scope: "workspace", Type: "flag", Data: map[string]json.RawMessage{
			"enabled": json.RawMessage("true"), "rollout_percent": json.RawMessage("0"),
			"include_users": json.RawMessage(`[{"id":42}]`), "exclude_users": json.RawMessage("[]"),
		}},
	}}
	h := scopedHandler(nil, func(context.Context) (ProductView, error) { return view, nil }, "bff", "workspace")
	for _, tc := range []struct {
		peer, key, actor, auth string
		status                 int
		enabled                string
	}{
		{"workspace", "workspace", "42", "", 200, "true"},
		{"workspace", "workspace", "43", "", 200, "false"},
		{"workspace", "wrong", "42", "", 403, ""},
		{"workspace", "workspace", "42", "Bearer other", 403, ""},
		{"workspace", "workspace", "not-a-number", "", 400, ""},
		{"bff", "bff", "42", "", 403, ""},
		{"", "workspace", "42", "", 403, ""},
	} {
		r := httptest.NewRequest("GET", productconfig.ScopePath, nil)
		r.Header.Set(productconfig.WorkspaceKeyHeader, tc.key)
		r.Header.Set("X-BFF-Key", tc.key)
		r.Header.Set(productconfig.WorkspaceActorHeader, tc.actor)
		if tc.peer != "" {
			r.TLS = testConsumerTLS(tc.peer)
		}
		if tc.auth != "" {
			r.Header.Set("Authorization", tc.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || tc.enabled != "" && w.Body.String() != `{"flags":{"workspace.notebook_run_all":`+tc.enabled+`},"configs":{}}`+"\n" {
			t.Fatalf("actor status %d, want %d", w.Code, tc.status)
		}
	}
}
