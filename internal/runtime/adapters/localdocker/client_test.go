package localdocker

import (
	"archive/tar"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/usecase"
	"github.com/google/uuid"
)

// TestConfigureStagesCredentialsOnce проверяет запись TLS перед первым запуском агента.
func TestConfigureStagesCredentialsOnce(t *testing.T) {
	id := uuid.MustParse("b28c8826-0352-4893-9123-6cd9f1c53e1e")
	writes := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1.45/containers/"+resourceName("dev", id, "server")+"/json":
			_, _ = io.WriteString(w, `{"Id":"agent","Config":{"Labels":{"ru.cellestial.local-runtime":"dev","ru.cellestial.local-session":"b28c8826-0352-4893-9123-6cd9f1c53e1e","ru.cellestial.local-kind":"server"}}}`)
		case r.Method == http.MethodHead && r.URL.Query().Get("path") == "/run/cellestial-tls/ready":
			if writes == 0 {
				w.WriteHeader(http.StatusNotFound)
			}
		case r.Method == http.MethodPut && r.URL.Query().Get("path") == "/run/cellestial-tls":
			writes++
			archive := tar.NewReader(r.Body)
			for _, expected := range []struct{ file, value string }{{"ca.crt", "ca"}, {"agent.crt", "cert"}, {"agent.key", "key"}, {"ready", ""}} {
				entry, err := archive.Next()
				if err != nil {
					t.Error(err)
					return
				}
				body, err := io.ReadAll(archive)
				if err != nil || entry.Name != expected.file || string(body) != expected.value || entry.Mode != 0o400 {
					t.Errorf("unexpected TLS entry %q, err=%v", entry.Name, err)
				}
			}
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	provider := Provider{client: client{http: &http.Client{Transport: inProcessTransport(handler)}, base: "http://docker"}, scope: "dev", ca: []byte("ca")}
	for range 2 {
		if err := provider.Configure(t.Context(), usecase.HostConfig{Name: id, ServerCertPEM: []byte("cert"), ServerKeyPEM: []byte("key")}); err != nil {
			t.Fatal(err)
		}
	}
	if writes != 1 {
		t.Fatalf("got %d writes, want one", writes)
	}
}

type inProcessTransport http.HandlerFunc

// RoundTrip проверяет границу Docker HTTP без открытия тестового порта.
func (handler inProcessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := httptest.NewRecorder()
	http.HandlerFunc(handler).ServeHTTP(out, req)
	return out.Result(), nil
}
