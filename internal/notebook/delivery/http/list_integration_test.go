package delivery

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/api"
)

// TestListNotebooksPersonalAccess проверяет список получателя через HTTP и PostgreSQL.
func TestListNotebooksPersonalAccess(t *testing.T) {
	pool := pgtest.NewDatabase(t, "TEST_POSTGRES_DSN")
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO identity.users(id,login,password_hash) OVERRIDING SYSTEM VALUE
		VALUES (1,'reader','hash'),(2,'owner','hash'),(3,'other','hash')`); err != nil {
		t.Fatal(err)
	}
	uc := usecase.NewNotebookUsecase(postgres.NewNotebookRepository(pool), usecase.NoActiveSessions{},
		cursor.New([]byte("list-integration-key")), usecase.WithUsers(pgtest.UsersFixture{DB: pool}))
	create := func(userID int64, name string) int64 {
		t.Helper()
		notebook, err := uc.Create(ctx, userID, name)
		if err != nil {
			t.Fatal(err)
		}
		return notebook.ID
	}
	list := func(query string, total, matched int64) api.NotebookListPage {
		t.Helper()
		rec := do(t, uc, http.MethodGet, "/notebooks"+query, "", true)
		var page api.NotebookListPage
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, response = %s", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.TotalCount != total || page.MatchedCount != matched {
			t.Fatalf("counts for %q: %+v", query, page)
		}
		return page
	}
	assertCard := func(page api.NotebookListPage, id int64, login string, role api.NotebookSummaryRole) {
		t.Helper()
		if len(page.Items) != 1 || page.Items[0].Id != id || page.Items[0].OwnerLogin != login || page.Items[0].Role != role {
			t.Fatalf("expected card %d with owner %s and role %s, got %+v", id, login, role, page)
		}
	}
	shared := create(2, "shared note")
	create(3, "private note")
	token, err := uc.SetPublicLink(ctx, shared, 2, true)
	if err != nil || token == nil {
		t.Fatalf("public link: %v", err)
	}
	if rec := do(t, uc, http.MethodGet, "/shared/"+*token, "", true); rec.Code != http.StatusOK {
		t.Fatalf("public link status = %d, response = %s", rec.Code, rec.Body)
	}
	if page := list("", 0, 0); len(page.Items) != 0 {
		t.Fatal(page)
	}
	if err := uc.PatchSharing(ctx, shared, 2, "reader", new(domain.RoleViewer)); err != nil {
		t.Fatal(err)
	}
	assertCard(list("", 1, 1), shared, "owner", "viewer")
	if err := uc.PatchSharing(ctx, shared, 2, "reader", new(domain.RoleCommenter)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE identity.users SET login='renamed' WHERE id=2`); err != nil {
		t.Fatal(err)
	}
	assertCard(list("", 1, 1), shared, "renamed", "commenter")

	own := create(1, "own note")
	create(1, "other title")
	if _, err := pool.Exec(ctx, `UPDATE workspace.notebooks SET updated_at='2026-11-30T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	const query = "?search=note&limit=1"
	first := list(query, 3, 2)
	assertCard(first, own, "reader", "owner")
	if first.NextCursor == nil {
		t.Fatal("missing next cursor")
	}
	second := list(query+"&cursor="+url.QueryEscape(*first.NextCursor), 3, 2)
	assertCard(second, shared, "renamed", "commenter")
	if second.NextCursor != nil {
		t.Fatal("unexpected next cursor")
	}
	if err := uc.PatchSharing(ctx, shared, 2, "reader", nil); err != nil {
		t.Fatal(err)
	}
	assertCard(list("?search=note", 2, 1), own, "reader", "owner")
	if page := list("", 2, 2); len(page.Items) != 2 || page.Items[1].Id != own {
		t.Fatal(page)
	}
}
