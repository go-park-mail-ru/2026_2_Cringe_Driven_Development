package localdocker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
)

const apiVersion = "/v1.45"

var errMissing = errors.New("docker resource missing")
var errConflict = errors.New("docker resource already exists")

type client struct {
	http *http.Client
	base string
}

// localClient ограничивает Docker-запросы локальным Unix socket.
func localClient(metrics ...*observability.HTTPClientMetrics) client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", "/var/run/docker.sock")
	}}
	var measured http.RoundTripper = transport
	if len(metrics) > 0 && metrics[0] != nil {
		measured = observability.HTTPRoundTrip(func(req *http.Request) (*http.Response, error) {
			return metrics[0].Measure("docker", dockerOperation, transport.RoundTrip, req)
		})
	}
	return client{http: &http.Client{Transport: measured, Timeout: 30 * time.Second}, base: "http://docker"}
}

// dockerOperation оставляет только название коллекции без ID и параметров.
func dockerOperation(req *http.Request) string {
	collection, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, apiVersion+"/"), "/")
	return collection
}

// call выполняет запрос и декодирует результат, исключая ответ Docker из ошибок.
func (c client) call(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	var contentType string
	switch value := input.(type) {
	case []byte:
		body, contentType = bytes.NewReader(value), "application/x-tar"
	case nil:
	default:
		payload, err := json.Marshal(value)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(payload), "application/json"
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+apiVersion+path, body)
	if err != nil {
		return err
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return errMissing
	case http.StatusConflict:
		return errConflict
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("docker %s: HTTP %d", method, response.StatusCode)
	}
	if output != nil {
		return json.NewDecoder(response.Body).Decode(output)
	}
	_, err = io.Copy(io.Discard, response.Body)
	return err
}

// queryFilters кодирует фильтры Docker по типу и меткам.
func queryFilters(flags url.Values, labels ...string) string {
	value, _ := json.Marshal(map[string][]string{"label": labels})
	flags.Set("filters", string(value))
	return "?" + flags.Encode()
}
