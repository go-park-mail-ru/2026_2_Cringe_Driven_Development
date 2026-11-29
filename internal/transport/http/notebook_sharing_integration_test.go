package httptransport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/authn"
	notebookcursor "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	notebookdb "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	notebookusecase "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
)

func TestNotebookSharingHTTPPostgres(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "TEST_POSTGRES_DSN")
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,login,password_hash) OVERRIDING SYSTEM VALUE VALUES(1,'owner','hash'),(2,'reader','hash'),(3,'other','hash')`); err != nil {
		t.Fatal(err)
	}
	repo := notebookdb.NewNotebookRepository(pool)
	uc := notebookusecase.NewNotebookUsecase(repo, notebookusecase.NoActiveSessions{}, notebookcursor.New([]byte("sharing-http-cursor")),
		notebookusecase.WithUsers(pgtest.UsersFixture{DB: pool}))
	n, err := uc.Create(ctx, 1, "Original")
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[int64]string{1: "owner-token", 2: "reader-token", 3: "other-token", 99: "invalid-token"}
	verify := routerVerifier(func(_ context.Context, token string) (authn.Principal, error) {
		for _, id := range []int64{1, 2, 3} {
			if tokens[id] == token {
				return authn.Principal{UserID: id}, nil
			}
		}
		return authn.Principal{}, authn.ErrInvalidSession
	})
	router, err := NewWorkspaceRouter(WorkspaceHandlers{
		NotebookHandler: notebookdelivery.NewHandler(uc),
		RuntimeHandler:  runtimedelivery.NewHandler(nil),
	}, verify, "sharing-http-bff", nil)
	if err != nil {
		t.Fatal(err)
	}
	send := func(method, path, body string, user int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, BaseURL+path, strings.NewReader(body))
		req.Header.Set("X-BFF-Key", "sharing-http-bff")
		if user != 0 {
			req.Header.Set("Authorization", "Bearer "+tokens[user])
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	request := func(method, path, body string, user int64, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := send(method, path, body, user)
		if rec.Code != want {
			t.Fatalf("%s %s user=%d: status=%d want=%d body=%s", method, path, user, rec.Code, want, rec.Body.String())
		}
		return rec
	}
	path := fmt.Sprintf("/notebooks/%d", n.ID)
	comments := fmt.Sprintf("%s/content/cells/%s/comments", path, n.Cells[0].ID)
	request(http.MethodPatch, path+"/sharing", `{"login":"READER","role":"commenter"}`, 1, 204)
	for _, suffix := range []string{"", "/content"} {
		rec := request(http.MethodGet, path+suffix, "", 2, 200)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("reader response is cacheable")
		}
		request(http.MethodGet, path+suffix, "", 3, 404)
		request(http.MethodGet, path+suffix, "", 0, 401)
	}
	request(http.MethodGet, path+"/sharing", "", 2, 404)
	request(http.MethodPost, comments, `{"text":"before revocation"}`, 2, 201)
	request(http.MethodPatch, path, `{"name":"Forbidden"}`, 2, 404)
	cloneResponse := request(http.MethodPost, path+"/clone", `{"name":" My copy "}`, 2, 201)
	var copyBody struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Access struct {
			Owner bool `json:"is_owner"`
			Edit  bool `json:"can_edit"`
		} `json:"access"`
	}
	if err = json.Unmarshal(cloneResponse.Body.Bytes(), &copyBody); err != nil {
		t.Fatal(err)
	}
	if copyBody.ID == n.ID || copyBody.ID <= 0 || copyBody.Name != "My copy" || !copyBody.Access.Owner || !copyBody.Access.Edit {
		t.Fatalf("invalid clone: %+v", copyBody)
	}
	copyPath := fmt.Sprintf("/notebooks/%d", copyBody.ID)
	request(http.MethodGet, copyPath, "", 2, 200)
	sharingResponse := request(http.MethodGet, copyPath+"/public-link", "", 2, 200)
	if !strings.Contains(sharingResponse.Body.String(), `"link_token":null`) {
		t.Fatal(sharingResponse.Body.String())
	}
	listResponse := request(http.MethodGet, "/notebooks", "", 2, 200)
	if !strings.Contains(listResponse.Body.String(), `"name":"My copy"`) {
		t.Fatal(listResponse.Body.String())
	}
	enableLink := func() string {
		rec := request(http.MethodPut, path+"/public-link", "", 1, 200)
		var result struct {
			Token string `json:"link_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Token == "" {
			t.Fatalf("invalid link: %s, %v", rec.Body.String(), err)
		}
		return result.Token
	}
	request(http.MethodPatch, path+"/sharing", `{"login":"reader","role":null}`, 1, 204)
	token := enableLink()
	var shared api.Notebook
	if err := json.Unmarshal(request(http.MethodGet, "/shared/"+token, "", 2, 200).Body.Bytes(), &shared); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, comments, `{"text":"after revocation"}`, 2, 404)
	if shared.Access.CanComment {
		t.Fatal("revoked commenter retained comment permission through link")
	}
	request(http.MethodGet, path, "", 2, 404)
	for _, role := range []string{`"viewer"`, `"commenter"`, `null`} {
		request(http.MethodPatch, path+"/sharing", `{"login":"other","role":`+role+`}`, 1, 204)
		if got := request(http.MethodGet, path+"/public-link", "", 1, 200).Body.String(); !strings.Contains(got, token) {
			t.Fatalf("reader change replaced link: %s", got)
		}
		request(http.MethodGet, "/shared/"+token, "", 3, 200)
		request(http.MethodGet, path, "", 2, 404)
	}
	if enableLink() != token {
		t.Fatal("repeated PUT changed token")
	}
	for _, suffix := range []string{"", "/content"} {
		request(http.MethodGet, "/shared/"+token+suffix, "", 0, 401)
		request(http.MethodGet, "/shared/"+token+suffix, "", 3, 200)
		request(http.MethodGet, path+suffix, "", 3, 404)
	}
	request(http.MethodPost, path+"/clone", `{"name":"Link copy"}`, 3, 404)
	unknown := request(http.MethodPatch, path+"/sharing", `{"login":"missing","role":"viewer"}`, 1, 400)
	if !strings.Contains(unknown.Body.String(), `"code":"unknown_login"`) {
		t.Fatal(unknown.Body.String())
	}
	request(http.MethodGet, "/shared/"+token, "", 3, 200)
	request(http.MethodPost, path+"/clone", `{"name":"Anonymous copy"}`, 0, 401)
	request(http.MethodGet, path, "", 99, 401)
	noBFF := httptest.NewRequest(http.MethodGet, BaseURL+path, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, noBFF)
	if rec.Code != 403 {
		t.Fatalf("missing BFF: got %d", rec.Code)
	}
	request(http.MethodDelete, path+"/public-link", "", 1, 204)
	request(http.MethodDelete, path+"/public-link", "", 1, 204)
	request(http.MethodGet, "/shared/"+token, "", 2, 404)
	request(http.MethodPatch, path+"/sharing", `{"login":"other","role":"viewer"}`, 1, 204)
	if got := request(http.MethodGet, path+"/public-link", "", 1, 200).Body.String(); !strings.Contains(got, `"link_token":null`) {
		t.Fatal(got)
	}
	request(http.MethodPatch, path+"/sharing", `{"login":"reader","role":"commenter"}`, 1, 204)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var link, revoke *httptest.ResponseRecorder
	wg.Go(func() {
		<-start
		link = send(http.MethodPut, path+"/public-link", "", 1)
	})
	wg.Go(func() {
		<-start
		revoke = send(http.MethodPatch, path+"/sharing", `{"login":"reader","role":null}`, 1)
	})
	close(start)
	wg.Wait()
	if link.Code != 200 || revoke.Code != 204 {
		t.Fatalf("concurrent link=%d %s revoke=%d %s", link.Code, link.Body, revoke.Code, revoke.Body)
	}
	var current api.NotebookPublicLink
	if err := json.Unmarshal(link.Body.Bytes(), &current); err != nil || current.LinkToken == nil || *current.LinkToken == token {
		t.Fatalf("invalid new token: %s, %v", link.Body, err)
	}
	request(http.MethodGet, "/shared/"+*current.LinkToken, "", 2, 200)
	request(http.MethodGet, path, "", 3, 200)
	request(http.MethodPatch, path+"/sharing", `{"login":"other"}`, 1, 400)
	request(http.MethodPut, path+"/sharing", "", 1, 405)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		request(method, path+"/public-link", "", 2, 404)
	}
	for _, suffix := range []string{"", "/content"} {
		request(http.MethodGet, path+suffix, "", 0, 401)
		request(http.MethodGet, path+suffix, "", 2, 404)
	}
	for _, suffix := range []string{"", "/content"} {
		request(http.MethodGet, "/shared/"+token+suffix, "", 3, 404)
	}
	request(http.MethodDelete, path, "", 1, 204)
	request(http.MethodGet, copyPath, "", 2, 200)
}
