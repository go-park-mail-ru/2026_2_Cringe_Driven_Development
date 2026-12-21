package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
)

type testAuthorization struct{}

func (testAuthorization) Authenticate(_ context.Context, token string) (oauth.Grant, error) {
	if token != "test-mcp-token" {
		return oauth.Grant{}, oauth.ErrInvalidToken
	}
	return oauth.Grant{ClientID: "test", UserID: 1, NotebookID: 2, Scope: oauth.Read}, nil
}

func (testAuthorization) Exchange(context.Context, oauth.TokenRequest) (oauth.Token, error) {
	return oauth.Token{}, oauth.ErrInvalidGrant
}

type testTools struct{}

func (testTools) List() []mcp.Definition { return []mcp.Definition{{Name: "read_cell"}} }
func (testTools) Call(_ context.Context, _ oauth.Grant, _ string, _ json.RawMessage) (mcp.Result, error) {
	return mcp.Result{}, mcp.OperationError{Code: "not_found", Message: "Cell not found"}
}

func testHandler() http.Handler {
	return NewHandler(oauth.Config{Origin: "https://cellestial.example"}, testAuthorization{}, testTools{}, nil, "test")
}

// TestMCPHTTPBoundaries covers authorization, Origin, method, and bounded POST.
func TestMCPHTTPBoundaries(t *testing.T) {
	h := testHandler()
	for _, tc := range []struct {
		name, method, bearer, origin string
		want                         int
	}{
		{"missing token", "POST", "", "", 401},
		{"foreign bearer", "POST", "other", "", 401},
		{"foreign origin", "POST", "test-mcp-token", "https://elsewhere.example", 403},
		{"no SSE", "GET", "test-mcp-token", "", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/mcp", nil)
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d", rec.Code, tc.want)
			}
			if tc.want == 401 && !strings.Contains(rec.Header().Get("WWW-Authenticate"), "resource_metadata=") {
				t.Fatal("missing protected-resource challenge")
			}
		})
	}
	req := mcpRequest(strings.Repeat(" ", mcp.BodyLimit+1))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 413 {
		t.Fatalf("unbounded body: %d", rec.Code)
	}
}

func mcpRequest(body string) *http.Request {
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test-mcp-token")
	return req
}

// TestMCPInitializeAndIDs checks exact correlation and the configured revision.
func TestMCPInitializeAndIDs(t *testing.T) {
	h := testHandler()
	for _, tc := range []struct {
		body, version string
		status        int
		marker        string
	}{
		{`{"jsonrpc":"2.0","id":900719925474099312345,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, "", 200, `"id":900719925474099312345`},
		{`{"jsonrpc":"2.0","id":"001","method":"ping"}`, ProtocolVersion, 200, `"id":"001"`},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, ProtocolVersion, 202, ""},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "2020-01-01", 400, ""},
		{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "", 200, `"code":-32600`},
		{`{"jsonrpc":"2.0","id":1,"method":"nope"}`, "", 200, `"code":-32601`},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_cell","arguments":{}}}`, "", 200, `"isError":true`},
	} {
		r := mcpRequest(tc.body)
		if tc.version != "" {
			r.Header.Set("MCP-Protocol-Version", tc.version)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || tc.marker != "" && !strings.Contains(w.Body.String(), tc.marker) || tc.marker == "" && w.Body.Len() != 0 {
			t.Fatalf("unexpected response for %s: %d %s", tc.body, w.Code, w.Body.String())
		}
		if strings.Contains(tc.body, `"method":"initialize"`) && !strings.Contains(w.Body.String(), ProtocolVersion) {
			t.Fatal("initialization did not select supported version")
		}
	}
}

// TestOAuthMetadataAndToken verifies advertised endpoints and failure shape.
func TestOAuthMetadataAndToken(t *testing.T) {
	h := testHandler()
	for path, marker := range map[string]string{
		"/.well-known/oauth-protected-resource/mcp": `"resource":"https://cellestial.example/mcp"`,
		"/.well-known/oauth-authorization-server":   `"authorization_response_iss_parameter_supported":true`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), marker) {
			t.Fatalf("bad metadata: %s", path)
		}
	}
	r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader("grant_type=authorization_code"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_grant") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("token error: %d %s", w.Code, w.Body.String())
	}
}

type countingTools struct {
	testTools
	calls int
}

func (t *countingTools) Call(ctx context.Context, grant oauth.Grant, name string, args json.RawMessage) (mcp.Result, error) {
	t.calls++
	return t.testTools.Call(ctx, grant, name, args)
}

// TestOversizedRPCIDCannotInvokeTool проверяет отказ до выполнения операции.
func TestOversizedRPCIDCannotInvokeTool(t *testing.T) {
	tools := &countingTools{}
	h := NewHandler(oauth.Config{Origin: "https://cellestial.example"}, testAuthorization{}, tools, nil, "test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mcpRequest(`{"jsonrpc":"2.0","id":"`+strings.Repeat("x", 1024)+`","method":"tools/call","params":{"name":"read_cell"}}`))
	if tools.calls != 0 || !strings.Contains(w.Body.String(), `"code":-32600`) {
		t.Fatalf("oversized request reached the tool: calls=%d status=%d", tools.calls, w.Code)
	}
}
