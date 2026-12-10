// Package pdf передаёт сохранённый IPYNB конвертеру через приватный Unix-сокет.
package pdf

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
)

// Renderer использует HTTP поверх Unix-сокета без сетевого доступа к конвертеру.
type Renderer struct {
	client *http.Client
}

// NewRenderer принимает абсолютный путь к общему сокету Workspace и конвертера.
func NewRenderer(socket string) *Renderer {
	dialer := net.Dialer{}
	return &Renderer{client: &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Render передаёт снимок заданного размера и пишет PDF в output до отмены ctx.
func (r *Renderer) Render(ctx context.Context, title string, input io.Reader, size int64, output io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://notebook-pdf/render", input)
	if err != nil {
		return err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/x-ipynb+json")
	req.Header.Set("X-Notebook-Title", base64.RawURLEncoding.EncodeToString([]byte(title)))
	res, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return usecase.ErrPDFUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		if res.Header.Get("Content-Type") != "application/pdf" {
			return errors.New("unexpected PDF converter content type")
		}
		_, err = io.Copy(output, res.Body)
		return err
	case http.StatusRequestEntityTooLarge:
		return domain.ErrTooLarge
	case http.StatusServiceUnavailable:
		return usecase.ErrPDFUnavailable
	case http.StatusGatewayTimeout:
		return context.DeadlineExceeded
	default:
		return errors.New("unexpected PDF converter response")
	}
}
