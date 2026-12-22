package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	mcphttp "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	mcppostgres "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth/postgres"
	mcptools "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/tools"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	nbpg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	N "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	runtimepg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/postgres"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	R "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	sessions "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	httptransport "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/security"
	"github.com/google/uuid"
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
	var other int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('mcp-other','fixture') RETURNING id").Scan(&other); err != nil {
		t.Fatal(err)
	}
	create := func(owner int64, name string) N.Notebook {
		t.Helper()
		value, err := books.Create(ctx, N.Notebook{OwnerID: owner, Name: name, Document: N.Document{NBFormat: 4, NBFormatMinor: 5}, Cells: []N.Cell{
			{ID: "answer", Kind: N.CellKindCode, Source: "print(42)"},
			{ID: "note", Kind: N.CellKindMarkdown, Source: "notes"},
			{ID: "last", Kind: N.CellKindCode, Source: "print(44)"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	second := create(user, "MCP second")
	shared := create(other, "MCP shared")
	private := create(other, "MCP private")
	setSharing := func(value N.Notebook) {
		t.Helper()
		if _, err := pool.Exec(ctx, "INSERT INTO workspace.notebook_readers(notebook_id,user_id,role) VALUES($1,$2,'viewer')", value.ID, user); err != nil {
			t.Fatal(err)
		}
	}
	setSharing(shared)
	cfg := oauth.Config{Origin: "https://cellestial.example", ClientID: "codex", ClientName: "Codex", RedirectURI: "http://127.0.0.1:38766/callback"}
	runtimeStore := runtimepg.New(pool)
	runtime := sessions.NewService(runtimeStore, nil)
	uc := notebooks.NewNotebookUsecase(books, runtimeStore, cursor.New([]byte("mcp integration cursor key")), notebooks.WithUsers(pgtest.UsersFixture{DB: pool}))
	baseline := time.Now().Truncate(time.Microsecond)
	now := baseline
	auth := oauth.NewService(cfg, mcppostgres.New(pool), func() time.Time { return now })
	mcpBooks := struct {
		*nbpg.NotebookRepository
		*notebooks.NotebookUsecase
	}{books, uc}
	registry, registryErr := mcptools.NewRegistry(mcpBooks, runtime)
	if registryErr != nil {
		t.Fatal(registryErr)
	}
	identity := mcpTestIdentity{user}
	handler, routerErr := httptransport.NewWorkspaceRouter(httptransport.WorkspaceHandlers{
		NotebookHandler: notebookdelivery.NewHandler(uc), RuntimeHandler: runtimedelivery.NewHandler(runtime),
		MCP:        mcphttp.NewHandler(cfg, auth, registry, nil, "test"),
		MCPPrivate: mcphttp.NewConsentHandler("/api/v1/mcp", cfg.ClientID, auth, security.AuthenticateWorkspace(identity), nil),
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
			t.Fatalf("%s %s: status=%d want %d, response=%s", method, path, w.Code, want, w.Body.String())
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
	send("POST", path+"/decision", "application/json", `{"approve":true}`, "identity-fixture", "bff-test", 403)
	send("POST", path+"/preview", "application/json", `{}`, "", "bff-test", 401)
	w = send("POST", path+"/preview", "application/json", `{}`, "identity-fixture", "bff-test", 200)
	if !strings.Contains(w.Body.String(), `"client_name":"Codex"`) || !strings.Contains(w.Body.String(), `"expires_at"`) {
		t.Fatal("invalid preview response")
	}
	send("POST", path+"/decision", "application/json", `{}`, "identity-fixture", "bff-test", 400)
	w = send("POST", path+"/decision", "application/json", `{"approve":true}`, "identity-fixture", "bff-test", 200)
	send("POST", path+"/decision", "application/json", `{"approve":true}`, "identity-fixture", "bff-test", 404)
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
	w = send("POST", "/api/v1/mcp/consents", "application/json", marshal(values), "", "bff-test", 200)
	if err := json.NewDecoder(w.Body).Decode(&consent); err != nil {
		t.Fatal(err)
	}
	denialPath := "/api/v1/mcp/consents/" + consent.ID
	send("POST", denialPath+"/preview", "application/json", `{}`, "identity-fixture", "bff-test", 200)
	denial := send("POST", denialPath+"/decision", "application/json", `{"approve":false}`, "identity-fixture", "bff-test", 200)
	if err := json.NewDecoder(denial.Body).Decode(&decision); err != nil {
		t.Fatal(err)
	}
	denied, denyParseErr := url.Parse(decision.RedirectURI)
	if denyParseErr != nil || denied.Query().Get("error") != "access_denied" || denied.Query().Get("state") != "fixture" || denied.Query().Get("code") != "" {
		t.Fatal("invalid denial callback")
	}
	send("POST", denialPath+"/decision", "application/json", `{"approve":true}`, "identity-fixture", "bff-test", 404)
	form := url.Values{"grant_type": {"authorization_code"}, "code": {target.Query().Get("code")}, "client_id": {cfg.ClientID},
		"redirect_uri": {cfg.RedirectURI}, "code_verifier": {verifier}}
	form.Set("code_verifier", strings.Repeat("y", 43))
	send("POST", "/oauth/token", "application/x-www-form-urlencoded", form.Encode(), "", "", 400)
	form.Set("code_verifier", verifier)
	w = send("POST", "/oauth/token", "application/x-www-form-urlencoded", form.Encode(), "", "", 200)
	send("POST", "/oauth/token", "application/x-www-form-urlencoded", form.Encode(), "", "", 400)
	var token oauth.Token
	if err := json.NewDecoder(w.Body).Decode(&token); err != nil || token.Scope != oauth.AccountScope || token.ExpiresIn != 2592000 {
		t.Fatal("invalid fixture token response")
	}
	rpc := func(name string, args map[string]any, want int) *httptest.ResponseRecorder {
		t.Helper()
		body := marshal(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args}})
		return send(http.MethodPost, "/mcp", "application/json", body, token.AccessToken, "", want)
	}
	read := func(value N.Notebook) map[string]any {
		return map[string]any{"notebook_id": strconv.FormatInt(value.ID, 10), "cell_id": "answer"}
	}
	wantOutput := func(w *httptest.ResponseRecorder, snippets ...string) {
		t.Helper()
		for _, snippet := range snippets {
			if !strings.Contains(w.Body.String(), snippet) {
				t.Fatalf("missing %s in %s", snippet, w.Body.String())
			}
		}
	}
	wantOutput(rpc("read_cell", read(book), 200), `"execution_count":1`, `"text":"42"`)
	wantOutput(rpc("read_cell", read(second), 200), `"source":"print(42)"`)
	wantOutput(rpc("read_cell", read(shared), 200), `"source":"print(42)"`)
	wantOutput(rpc("read_cell", read(private), 200), `"code":"not_found"`)
	wantOutput(rpc("start_runtime", map[string]any{"notebook_id": strconv.FormatInt(shared.ID, 10), "request_id": "fixture"}, 200), `"code":"permission_denied"`)
	revision, readErr := books.ReadableCellIndex(ctx, second.ID, user)
	if readErr != nil {
		t.Fatal(readErr)
	}
	edit := read(second)
	edit["expected_revision"], edit["source"] = revision.Hash, "print(43)"
	wantOutput(rpc("edit_cell", edit, 200), `"source_hash"`)
	wantOutput(rpc("edit_cell", edit, 200), `"code":"revision_conflict"`)
	wantOutput(rpc("read_cell", read(second), 200), `"source":"print(43)"`)
	wantOutput(send("GET", "/api/v1/notebooks/"+strconv.FormatInt(second.ID, 10)+"/content", "", "", "identity-fixture", "bff-test", 200), `"source":"print(43)"`)
	start := map[string]any{"notebook_id": strconv.FormatInt(second.ID, 10), "request_id": "mcp-fixture"}
	w = rpc("start_runtime", start, 200)
	wantOutput(w, `"status":"PROVISIONING"`)
	var started struct {
		Result struct {
			Data struct {
				ID string `json:"session_id"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.NewDecoder(w.Body).Decode(&started); err != nil || started.Result.Data.ID == "" {
		t.Fatal("missing session ID")
	}
	sid := started.Result.Data.ID
	wantOutput(rpc("start_runtime", start, 200), `"session_id":"`+sid+`"`)
	wantOutput(rpc("get_runtime_status", map[string]any{"notebook_id": strconv.FormatInt(book.ID, 10), "session_id": sid}, 200), `"code":"not_found"`)
	wantOutput(rpc("get_runtime_status", map[string]any{"notebook_id": start["notebook_id"], "session_id": sid}, 200), `"status":"PROVISIONING"`)
	checkMCPQueue(t, runtimeStore, books, user, second.ID, uuid.MustParse(sid), rpc, wantOutput)

	wantOutput(rpc("list_notebooks", map[string]any{"search": "shared", "limit": 1}, 200), `"role":"viewer"`, `"name":"MCP shared"`, `"next_cursor":null`)
	w = rpc("list_notebooks", map[string]any{"limit": 1}, 200)
	var page struct {
		Result struct {
			Data struct {
				Items []struct {
					ID string `json:"notebook_id"`
				} `json:"items"`
				Next string `json:"next_cursor"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.NewDecoder(w.Body).Decode(&page); err != nil || len(page.Result.Data.Items) != 1 || page.Result.Data.Next == "" {
		t.Fatal("expected a paginated catalog")
	}
	wantOutput(rpc("list_notebooks", map[string]any{"search": "shared", "cursor": page.Result.Data.Next}, 200), `"code":"invalid_arguments"`)
	w = rpc("list_notebooks", map[string]any{"limit": 1, "cursor": page.Result.Data.Next}, 200)
	if strings.Contains(w.Body.String(), `"notebook_id":"`+page.Result.Data.Items[0].ID+`"`) || strings.Contains(w.Body.String(), "MCP private") {
		t.Fatal("invalid next catalog page")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM workspace.notebook_readers WHERE notebook_id=$1 AND user_id=$2", shared.ID, user); err != nil {
		t.Fatal(err)
	}
	wantOutput(rpc("read_cell", read(shared), 200), `"code":"not_found"`)
	setSharing(private)
	wantOutput(rpc("read_cell", read(private), 200), `"source":"print(42)"`)
	now = baseline.Add(60 * 24 * time.Hour)
	if challenge := rpc("read_cell", read(book), 401).Header().Get("WWW-Authenticate"); !strings.Contains(challenge, `error="invalid_token"`) || !strings.Contains(challenge, "resource_metadata") {
		t.Fatalf("wrong expiry challenge: %s", challenge)
	}
	now = baseline
	grant, err := auth.Authenticate(ctx, token.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	w = send("GET", "/api/v1/mcp/grants", "", "", "identity-fixture", "bff-test", 200)
	wantOutput(w, `"client_name":"Codex"`, `"expires_at"`)
	send("DELETE", "/api/v1/mcp/grants/"+strconv.FormatInt(grant.ID, 10), "", "", "identity-fixture", "bff-test", 204)
	rpc("read_cell", read(book), 401)
}

func checkMCPQueue(t *testing.T, runtime *runtimepg.Store, books *nbpg.NotebookRepository, user, book int64, sid uuid.UUID,
	rpc func(string, map[string]any, int) *httptest.ResponseRecorder, wantOutput func(*httptest.ResponseRecorder, ...string),
) {
	t.Helper()
	ctx := t.Context()
	bookID := strconv.FormatInt(book, 10)
	source := sha256.Sum256([]byte("print(43)"))
	run := map[string]any{"notebook_id": bookID, "session_id": sid.String(), "execution_id": "single", "cell_id": "answer", "source_hash": hex.EncodeToString(source[:])}
	wantOutput(rpc("run_cell", run, 200), `"code":"runtime_not_ready"`)
	if err := runtime.Mutate(ctx, user, sid, func(session *R.Session) error {
		session.State, session.Stage = R.Ready, "ready"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stale := maps.Clone(run)
	stale["source_hash"] = strings.Repeat("a", 64)
	wantOutput(rpc("run_cell", stale, 200), `"code":"source_conflict"`)
	wantOutput(rpc("run_cell", run, 200), `"execution_id":"single"`)
	wantOutput(rpc("run_cell", run, 200), `"execution_id":"single"`)
	status := map[string]any{"notebook_id": bookID, "session_id": sid.String(), "execution_id": "single"}
	wantOutput(rpc("get_execution_status", status, 200), `"execution_id":"single"`, `"outputs":[]`)
	batch := map[string]any{"notebook_id": bookID, "session_id": sid.String(), "request_id": "all", "expected_revision": "stale"}
	wantOutput(rpc("run_notebook", batch, 200), `"code":"revision_conflict"`)
	snapshot, err := books.ReadableCellIndex(ctx, book, user)
	if err != nil {
		t.Fatal(err)
	}
	batch["expected_revision"] = snapshot.Hash
	w := rpc("run_notebook", batch, 200)
	wantOutput(w, `"execution_ids"`)
	if retry := rpc("run_notebook", batch, 200); retry.Body.String() != w.Body.String() {
		t.Fatal("batch replay returned different execution IDs")
	}
	queue, err := runtime.Queue(ctx, user, sid)
	if err != nil || len(queue.Items) != 3 || queue.Items[0].ExecutionID != "single" || queue.Items[1].CellID != "answer" || queue.Items[2].CellID != "last" {
		t.Fatalf("unexpected queue after MCP admission: %+v, %v", queue.Items, err)
	}
}
