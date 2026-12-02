package localdocker

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestDeleteServerRemovesOrphanKernel проверяет очистку kernel после исчезновения агента.
func TestDeleteServerRemovesOrphanKernel(t *testing.T) {
	const session = "b28c8826-0352-4893-9123-6cd9f1c53e1e"
	server := resourceName("dev", uuid.MustParse(session), "server")
	var deleted []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == apiVersion+"/containers/"+server+"/json":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == apiVersion+"/containers/json":
			if filter := r.URL.Query().Get("filters"); !strings.Contains(filter, session) {
				t.Errorf("missing session scope in filter: %s", filter)
			}
			_, _ = fmt.Fprintf(w, `[
				{"Id":"owned","Labels":{"ru.cellestial.local-runtime":"dev","ru.cellestial.local-session":%q,"ru.cellestial.local-kind":"kernel"}},
				{"Id":"foreign","Labels":{"ru.cellestial.local-runtime":"other","ru.cellestial.local-session":%q,"ru.cellestial.local-kind":"kernel"}}]`, session, session)
		case r.Method == http.MethodDelete:
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	p := Provider{client: client{http: &http.Client{Transport: inProcessTransport(handler)}, base: "http://docker"}, scope: "dev"}
	if err := p.DeleteServer(t.Context(), server); err != nil {
		t.Fatal(err)
	}
	if want := []string{apiVersion + "/containers/owned"}; !slices.Equal(deleted, want) {
		t.Fatalf("deleted %v, want %v", deleted, want)
	}
}

// TestListOwnedFindsServerThroughKernel проверяет, что после сбоя очистка находит kernel без агента.
func TestListOwnedFindsServerThroughKernel(t *testing.T) {
	id := uuid.MustParse("b28c8826-0352-4893-9123-6cd9f1c53e1e")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case apiVersion + "/containers/json":
			_, _ = fmt.Fprintf(w, `[{"Id":"kernel","Labels":{"ru.cellestial.local-runtime":"dev","ru.cellestial.local-session":%q,"ru.cellestial.local-kind":"kernel"}}]`, id.String())
		case apiVersion + "/networks":
			_, _ = io.WriteString(w, `[]`)
		case apiVersion + "/volumes":
			_, _ = io.WriteString(w, `{"Volumes":[]}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	p := Provider{client: client{http: &http.Client{Transport: inProcessTransport(handler)}, base: "http://docker"}, scope: "dev"}
	got, err := p.ListOwned(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SessionID != id || got[0].Kind != "server" || got[0].ID != resourceName("dev", id, "server") {
		t.Fatalf("unexpected owned resources: %+v", got)
	}
}
