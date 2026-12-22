package delivery

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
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

// TestListNotebooksAccessFilter проверяет фильтр доступа и признак общего блокнота через HTTP и PostgreSQL.
func TestListNotebooksAccessFilter(t *testing.T) {
	pool := pgtest.NewDatabase(t, "TEST_POSTGRES_DSN")
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO identity.users(id,login,password_hash) OVERRIDING SYSTEM VALUE
		VALUES (1,'reader','hash'),(2,'owner','hash')`); err != nil {
		t.Fatal(err)
	}
	uc := usecase.NewNotebookUsecase(postgres.NewNotebookRepository(pool), usecase.NoActiveSessions{},
		cursor.New([]byte("list-access-key")), usecase.WithUsers(pgtest.UsersFixture{DB: pool}))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	create := func(userID int64, name string) int64 {
		t.Helper()
		notebook, err := uc.Create(ctx, userID, name)
		check(err)
		return notebook.ID
	}
	list := func(query string) api.NotebookListPage {
		t.Helper()
		rec := do(t, uc, http.MethodGet, "/notebooks"+query, "", true)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, response = %s", query, rec.Code, rec.Body)
		}
		var page api.NotebookListPage
		check(json.Unmarshal(rec.Body.Bytes(), &page))
		return page
	}
	owned, invited := make([]int64, 0, 3), make([]int64, 0, 3)
	for _, name := range []string{"note a", "other", "note b"} {
		owned = append(owned, create(1, name))
		id := create(2, name)
		check(uc.PatchSharing(ctx, id, 2, "reader", new(domain.RoleViewer)))
		invited = append(invited, id)
	}
	// Чужой блокнот с одной лишь публичной ссылкой в список не входит.
	_, err := uc.SetPublicLink(ctx, create(2, "note link"), 2, true)
	check(err)
	// Одинаковое время проверяет границу страниц по ID.
	_, err = pool.Exec(ctx, `UPDATE workspace.notebooks SET updated_at='2026-12-22T00:00:00Z'`)
	check(err)

	for _, tc := range []struct {
		query string
		want  []int64
	}{
		{"?access=owned", []int64{owned[2], owned[1], owned[0]}},
		{"?access=shared_with_me", []int64{invited[2], invited[1], invited[0]}},
		{"?access=owned&search=note", []int64{owned[2], owned[0]}},
		{"?access=shared_with_me&search=note", []int64{invited[2], invited[0]}},
		{"?access=owned&search=missing", nil},
	} {
		var got []int64
		next := ""
		for range len(tc.want) + 1 {
			page := list(tc.query + "&limit=1" + next)
			if page.TotalCount != 6 || page.MatchedCount != int64(len(tc.want)) {
				t.Fatalf("%s: counts %d/%d", tc.query, page.MatchedCount, page.TotalCount)
			}
			for _, item := range page.Items {
				got = append(got, item.Id)
			}
			if page.NextCursor == nil {
				break
			}
			next = "&cursor=" + url.QueryEscape(*page.NextCursor)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s: ids = %v, want %v", tc.query, got, tc.want)
		}
	}

	first := list("?access=owned&limit=1")
	if first.NextCursor == nil {
		t.Fatal("missing next cursor")
	}
	rec := do(t, uc, http.MethodGet, "/notebooks?access=shared_with_me&cursor="+url.QueryEscape(*first.NextCursor), "", true)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"validation_error"`) {
		t.Fatalf("foreign cursor: %d %s", rec.Code, rec.Body)
	}

	for _, item := range list("?access=shared_with_me").Items {
		if !item.IsShared {
			t.Fatalf("invited notebook is not shared: %+v", item)
		}
	}
	link := func(enabled bool) func() error {
		return func() error {
			_, err := uc.SetPublicLink(ctx, owned[0], 1, enabled)
			return err
		}
	}
	role := func(value *domain.ShareRole) func() error {
		return func() error { return uc.PatchSharing(ctx, owned[0], 1, "owner", value) }
	}
	for _, step := range []struct {
		name   string
		change func() error
		want   bool
	}{
		{"private", func() error { return nil }, false},
		{"reader", role(new(domain.RoleViewer)), true},
		{"reader and link", link(true), true},
		{"link only", role(nil), true},
		{"revoked", link(false), false},
		{"link again", link(true), true},
		{"link revoked", link(false), false},
	} {
		check(step.change())
		for _, item := range list("?access=owned").Items {
			if want := item.Id == owned[0] && step.want; item.IsShared != want {
				t.Fatalf("%s: notebook %d is_shared = %t, want %t", step.name, item.Id, item.IsShared, want)
			}
		}
	}
}
