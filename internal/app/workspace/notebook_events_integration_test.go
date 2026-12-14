package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	notebookcursor "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	nbpg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	nbhttp "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	nbD "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/events"
	nbuc "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	storepg "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/postgres"
	delivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	D "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain"
	F "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/domain/workspacefile"
	UC "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceevents"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/testutil/pgtest"
	transport "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/adapters/security"
	useruc "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/user/usecase"
	"github.com/google/uuid"
)

func TestNotebookEventsAccessAndResume(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	bookStore := nbpg.NewNotebookRepository(pool)
	runtime := storepg.New(pool)
	var owner, reader, visitor int64
	for login, id := range map[string]*int64{"owner": &owner, "reader": &reader, "visitor": &visitor} {
		if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES($1,'hash') RETURNING id", login).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	create := func(name string) int64 {
		t.Helper()
		book, err := bookStore.Create(ctx, nbD.Notebook{OwnerID: owner, Name: name, Document: nbD.Document{NBFormat: 4, NBFormatMinor: 5}, Cells: []nbD.Cell{{ID: "cell", Kind: nbD.CellKindCode, Source: "print(42)"}}})
		if err != nil {
			t.Fatal(err)
		}
		return book.ID
	}
	id, other := create("events"), create("other")
	role := nbD.RoleViewer
	if err := bookStore.PatchSharing(ctx, id, owner, reader, &role); err != nil {
		t.Fatal(err)
	}
	link, linkErr := bookStore.SetPublicLink(ctx, id, owner, true)
	if linkErr != nil || link == nil {
		t.Fatalf("link %v: %v", link, linkErr)
	}
	issuer := security.NewAccessToken([]byte("event-http-integration-key"), time.Minute)
	key := []byte("event-cursor-integration-key")
	fileReplay := &notebookEventsFileReplay{started: make(chan uint64, 4), pages: make(chan F.Replay, 1), canceled: make(chan struct{}, 1)}
	service := events.New(bookStore, runtime, fileReplay, workspaceevents.New(pool), key, 60*time.Millisecond)
	handler, routerErr := transport.NewWorkspaceRouter(transport.WorkspaceHandlers{
		NotebookHandler: nbhttp.NewHandler(nbuc.NewNotebookUsecase(bookStore, runtime, notebookcursor.New(key))),
		RuntimeHandler:  delivery.NewHandler(UC.NewService(runtime, nil)),
		Events:          transport.NewNotebookEventsHandler(ctx, service, time.Second),
	}, accessVerifier{tokens: issuer}, "event-bff-key", nil)
	if routerErr != nil {
		t.Fatal(routerErr)
	}
	server := httptest.NewUnstartedServer(boundHTTP(handler, 30*time.Millisecond))
	server.Config.WriteTimeout = 35 * time.Millisecond
	server.Start()
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	open := func(book, user int64, body, key string, want int) (*http.Response, *bufio.Reader) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/api/v1/notebooks/%d/events", server.URL, book), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if user != 0 {
			token, issueErr := issuer.Issue(useruc.SessionClaims{UserID: user, SessionID: "integration", Version: 1})
			if issueErr != nil {
				t.Fatal(issueErr)
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("X-BFF-Key", key)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		if response.StatusCode != want {
			t.Fatalf("HTTP %d, want %d", response.StatusCode, want)
		}
		return response, bufio.NewReader(response.Body)
	}
	next := func(stream *bufio.Reader, want string) events.Message {
		t.Helper()
		for {
			line, err := stream.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == ": heartbeat\n" && want == "heartbeat" {
				return events.Message{}
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var msg events.Message
			if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Type != want {
				t.Fatalf("got %s, want %s", msg.Type, want)
			}
			return msg
		}
	}
	open(id, owner, "{}", "", 403)
	open(id, 0, "{}", "event-bff-key", 401)
	open(other, visitor, fmt.Sprintf(`{"shareToken":%q}`, *link), "event-bff-key", 404)
	ownerResponse, own := open(id, owner, "{}", "event-bff-key", 200)
	defer ownerResponse.Body.Close()
	if ownerResponse.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(ownerResponse.Header)
	}
	ownerStart := next(own, "resync_required")
	next(own, "heartbeat")
	idleResponse, idle := open(id, owner, fmt.Sprintf(`{"cursor":%q}`, ownerStart.Cursor), "event-bff-key", 200)
	next(idle, "heartbeat")
	idleResponse.Body.Close()
	readerResponse, personal := open(id, reader, "{}", "event-bff-key", 200)
	defer readerResponse.Body.Close()
	next(personal, "resync_required")
	linkResponse, shared := open(id, visitor, fmt.Sprintf(`{"shareToken":%q}`, *link), "event-bff-key", 200)
	defer linkResponse.Body.Close()
	if got := next(shared, "resync_required").Scopes; strings.Join(got, ",") != "document,slot" {
		t.Fatal(got)
	}

	source, err := bookStore.ExecutionSource(ctx, id, owner, "cell")
	if err != nil {
		t.Fatal(err)
	}
	output := json.RawMessage(`[{"output_type":"stream","name":"stdout","text":"42\n"}]`)
	if _, err = bookStore.SaveResult(ctx, id, owner, nbuc.CellResult{CellID: "cell", SourceVersion: source.SourceVersion, Outputs: output}); err != nil {
		t.Fatal(err)
	}
	if got := next(personal, "cell.output.changed"); got.CellID != "cell" {
		t.Fatal(got)
	}
	if got := next(shared, "cell.output.changed"); got.CellID != "cell" {
		t.Fatal(got)
	}
	if snapshot, readErr := bookStore.GetShared(ctx, *link, visitor, false); readErr != nil || !strings.Contains(string(snapshot.Cells[0].Outputs), "42") {
		t.Fatalf("snapshot: %+v %v", snapshot, readErr)
	}
	next(own, "cell.output.changed")

	if _, err = bookStore.CreateComment(ctx, id, "cell", owner, "hello"); err != nil {
		t.Fatal(err)
	}
	readerCursor := next(personal, "comments.changed").Cursor
	next(shared, "heartbeat")
	if err = bookStore.PatchSharing(ctx, id, owner, reader, nil); err != nil {
		t.Fatal(err)
	}
	for {
		line, readErr := personal.ReadString('\n')
		if readErr == io.EOF {
			break
		}
		if readErr != nil || strings.HasPrefix(line, "data: ") {
			t.Fatalf("revoked stream %q: %v", line, readErr)
		}
	}
	open(id, reader, fmt.Sprintf(`{"cursor":%q}`, readerCursor), "event-bff-key", 404)
	if _, err = bookStore.SetPublicLink(ctx, id, owner, false); err != nil {
		t.Fatal(err)
	}
	open(id, visitor, fmt.Sprintf(`{"shareToken":%q}`, *link), "event-bff-key", 404)

	ownerResponse.Body.Close()
	anotherResponse, another := open(other, owner, "{}", "event-bff-key", 200)
	defer anotherResponse.Body.Close()
	next(another, "resync_required")
	session, err := runtime.Start(ctx, D.Session{ID: uuid.New(), OwnerID: owner, NotebookID: id, RequestID: "start", Language: "python", State: D.Provisioning, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	next(another, "slot.changed")
	if err = runtime.Mutate(ctx, owner, session.ID, func(s *D.Session) error { s.State = D.Stopped; return nil }); err != nil {
		t.Fatal(err)
	}
	next(another, "slot.changed")
	restoredResponse, restored := open(id, owner, fmt.Sprintf(`{"cursor":%q}`, ownerStart.Cursor), "event-bff-key", 200)
	defer restoredResponse.Body.Close()
	count := 0
	for count < 2 {
		line, readErr := restored.ReadString('\n')
		if readErr != nil {
			t.Fatal(readErr)
		}
		if strings.Contains(line, `"type":"runtime.changed"`) && strings.Contains(line, session.ID.String()) {
			count++
		}
		if strings.Contains(line, `"type":"resync_required"`) {
			t.Fatalf("unnecessary resync %s", line)
		}
	}
	restoredResponse.Body.Close()
	ready, err := runtime.Start(ctx, D.Session{ID: uuid.New(), OwnerID: owner, NotebookID: id, RequestID: "files", Language: "python", State: D.Ready, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	fileResponse, files := open(id, owner, `{"socketId":"test-socket"}`, "event-bff-key", 200)
	if got := next(files, "resync_required").Scopes; strings.Join(got, ",") != "document,comments,runtime,files,slot" {
		t.Fatal(got)
	}
	fileReplay.pages <- F.Replay{Seq: 9, Events: []F.Event{
		{ProtocolVersion: 1, Type: "created", Seq: 7, SessionID: ready.ID.String(), Generation: ready.ID.String(), Path: "results/test.txt"},
		{ProtocolVersion: 1, Type: "transfer_updated", Seq: 8, SessionID: ready.ID.String(), Generation: ready.ID.String(), Transfer: &F.Transfer{Direction: "download", State: "completed"}},
	}}
	frame := next(files, "files.changed")
	if frame.SessionID != ready.ID.String() || *frame.Seq != 9 || len(frame.Events) != 2 || frame.Events[1].Transfer.State != "completed" {
		t.Fatalf("unexpected file page: %+v", frame)
	}
	for _, want := range []uint64{6, 9} {
		select {
		case seq := <-fileReplay.started:
			if seq != want {
				t.Fatalf("file reader at %d, want %d", seq, want)
			}
		case <-time.After(time.Second):
			t.Fatal("file read not started")
		}
	}
	fileResponse.Body.Close()
	select {
	case <-fileReplay.canceled:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not cancel file replay")
	}
	if err = workspaceevents.New(pool).Prune(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	expiredResponse, expired := open(id, owner, fmt.Sprintf(`{"cursor":%q}`, ownerStart.Cursor), "event-bff-key", 200)
	defer expiredResponse.Body.Close()
	next(expired, "resync_required")

}

type notebookEventsFileReplay struct {
	started  chan uint64
	pages    chan F.Replay
	canceled chan struct{}
}

func (f *notebookEventsFileReplay) Position(context.Context, int64, F.Target) (uint64, error) {
	return 6, nil
}

func (f *notebookEventsFileReplay) ReplayScoped(ctx context.Context, _ int64, _ F.Target, after uint64) (F.Replay, error) {
	f.started <- after
	select {
	case page := <-f.pages:
		return page, nil
	case <-ctx.Done():
		f.canceled <- struct{}{}
		return F.Replay{}, ctx.Err()
	}
}

func TestNotebookJournalMigrationAllowsOldWorkspaceWrites(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.NewDatabase(t, "RUNTIME_TEST_DATABASE_URL")
	bookStore := nbpg.NewNotebookRepository(pool)
	var owner int64
	if err := pool.QueryRow(ctx, "INSERT INTO identity.users(login,password_hash) VALUES('rollout-owner','hash') RETURNING id").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	book, err := bookStore.Create(ctx, nbD.Notebook{OwnerID: owner, Name: "rollout", Document: nbD.Document{NBFormat: 4, NBFormatMinor: 5}, Cells: []nbD.Cell{{ID: "cell", Kind: nbD.CellKindCode, Source: "print(42)"}}})
	if err != nil {
		t.Fatal(err)
	}
	// Роль видит таблицы, но пишет только в прежнюю. Прав на запись в новый журнал у неё нет.
	if _, err = pool.Exec(ctx, "GRANT UPDATE ON workspace.notebook_cell_data TO pg_read_all_data"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, "SET LOCAL ROLE pg_read_all_data"); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "UPDATE workspace.notebook_cell_data SET outputs='[]' WHERE notebook_id=$1", book.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	stream := workspaceevents.Stream{Kind: workspaceevents.Documents, ID: book.ID}
	page, err := workspaceevents.New(pool).Replay(ctx, stream, 0)
	if err != nil || len(page) != 1 || page[0].Type != "cell.output.changed" {
		t.Fatalf("journal %+v, %v", page, err)
	}
}
