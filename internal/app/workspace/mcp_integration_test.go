package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	mcphttp "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	mcppostgres "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth/postgres"
	mcptools "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/tools"
	nbpg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	runtimepg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/postgres"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	sessions "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	httptransport "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/security"
)

type mcpTestIdentity struct{ user int64 }

func (i mcpTestIdentity) Verify(_ context.Context, token string) (authn.Principal, error) {
	if token != "identity-fixture" {
		return authn.Principal{}, authn.ErrInvalidSession
	}
	return authn.Principal{UserID: i.user}, nil
}

// TestMCPWorkspaceFlow проверяет закрытое согласие, обмен, чтение без рантайма и отзыв через Workspace HTTP.
func TestMCPWorkspaceFlow(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "SERVICE_TEST_DATABASE_URL")
	var user int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('mcp-flow','fixture') RETURNING id").Scan(&user); err != nil {
		t.Fatal(err)
	}
	books := nbpg.NewNotebookRepository(pool)
	count := int64(1)
	book, createErr := books.Create(ctx, N.Notebook{OwnerID: user, Name: "MCP flow", Document: N.Document{NBFormat: 4, NBFormatMinor: 5}, Cells: []N.Cell{
		{ID: "answer", Kind: N.CellKindCode, Source: "print(42)", Outputs: json.RawMessage(`[{"text":"42"}]`),
			ExecutionCount: &count, HasExecutionCount: true, HasRuntimeMetadata: true},
	}})
	if createErr != nil {
		t.Fatal(createErr)
	}
	cfg := oauth.Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38766/callback"}
	runtimeStore := runtimepg.New(pool)
	runtime := sessions.NewService(runtimeStore, nil)
	uc := notebooks.NewNotebookUsecase(books, runtimeStore, nil)
	lookup := func(ctx context.Context, id, userID int64) (name string, owner bool, err error) {
		name, owner, err = books.ReadableIdentity(ctx, id, userID)
		if errors.Is(err, notebooks.ErrNotebookNotFound) {
			err = oauth.ErrNotFound
		}
		return name, owner, err
	}
	auth := oauth.NewService(cfg, mcppostgres.New(pool), lookup, nil)
	mcpBooks := struct {
		*nbpg.NotebookRepository
		*notebooks.NotebookUsecase
	}{books, uc}
	identity := mcpTestIdentity{user}
	handler, routerErr := httptransport.NewWorkspaceRouter(httptransport.WorkspaceHandlers{
		NotebookHandler: notebookdelivery.NewHandler(uc), RuntimeHandler: runtimedelivery.NewHandler(runtime),
		MCP:        mcphttp.NewHandler(cfg, auth, mcptools.NewRegistry(mcpBooks, lookup, runtime), nil, "test"),
		MCPPrivate: mcphttp.NewConsentHandler("/api/v1/mcp", auth, security.AuthenticateWorkspace(identity), nil),
	}, identity, "bff-test", nil)
	if routerErr != nil {
		t.Fatal(routerErr)
	}
	send := func(method, path, mime, body, token, serviceKey string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", mime)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if serviceKey != "" {
			req.Header.Set("X-BFF-Key", serviceKey)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: status=%d want %d", method, path, w.Code, want)
		}
		return w
	}
	marshal := func(value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	verifier := strings.Repeat("x", 43)
	digest := sha256.Sum256([]byte(verifier))
	values := url.Values{
		"client_id": {cfg.ClientID}, "redirect_uri": {cfg.RedirectURI}, "response_type": {"code"}, "state": {"fixture"},
		"resource": {cfg.Resource()}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])},
	}
	var consent struct{ ID string }
	w := send("POST", "/api/v1/mcp/consents", "application/json", marshal(values), "", "bff-test", 200)
	if err := json.NewDecoder(w.Body).Decode(&consent); err != nil || consent.ID == "" {
		t.Fatal("invalid consent fixture response")
	}
	path := "/api/v1/mcp/consents/" + consent.ID
	send("POST", path+"/preview", "application/json", marshal(map[string]any{"notebook_id": book.ID}), "identity-fixture", "bff-test", 200)
	w = send("POST", path+"/decision", "application/json", marshal(map[string]any{"notebook_id": book.ID, "approve": true}), "identity-fixture", "bff-test", 200)
	var decision struct {
		RedirectURI string `json:"redirect_uri"`
	}
	if err := json.NewDecoder(w.Body).Decode(&decision); err != nil {
		t.Fatal(err)
	}
	target, parseErr := url.Parse(decision.RedirectURI)
	if parseErr != nil || target.Query().Get("code") == "" {
		t.Fatal("invalid fixture callback")
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {target.Query().Get("code")}, "client_id": {cfg.ClientID},
		"redirect_uri": {cfg.RedirectURI}, "code_verifier": {verifier}}
	w = send("POST", "/oauth/token", "application/x-www-form-urlencoded", form.Encode(), "", "", 200)
	var token oauth.Token
	if err := json.NewDecoder(w.Body).Decode(&token); err != nil || token.Scope != "notebook:read" {
		t.Fatal("invalid fixture token response")
	}
	const read = `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"read_cell","arguments":{"cell_id":"answer"}}}`
	const run = `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"start_runtime","arguments":{"request_id":"fixture"}}}`
	w = send(http.MethodPost, "/mcp", "application/json", read, token.AccessToken, "", 200)
	if !strings.Contains(w.Body.String(), `"execution_count":1`) || !strings.Contains(w.Body.String(), `"text":"42"`) {
		t.Fatal("missing saved output")
	}
	w = send(http.MethodPost, "/mcp", "application/json", run, token.AccessToken, "", 200)
	if !strings.Contains(w.Body.String(), `"code":"permission_denied"`) {
		t.Fatal("read-only grant reached runtime")
	}
	grant, err := auth.Authenticate(ctx, token.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Revoke(ctx, user, grant.ID); err != nil {
		t.Fatal(err)
	}
	send(http.MethodPost, "/mcp", "application/json", read, token.AccessToken, "", 401)
}
