package localdocker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/usecase"
	"github.com/google/uuid"
)

const tlsDir = "/run/cellestial-tls"

// Configure передаёт серверное удостоверение в изолированный контейнер и открывает запуск gRPC.
func (p *Provider) Configure(ctx context.Context, cfg usecase.HostConfig) error {
	agent, err := p.inspectOwned(ctx, "containers", serverKind, cfg.Name)
	if err != nil {
		return err
	}
	archivePath := "/containers/" + agent.ID + "/archive"
	err = p.client.call(ctx, http.MethodHead, archivePath+"?path="+url.QueryEscape(tlsDir+"/ready"), nil, nil)
	if !errors.Is(err, errMissing) {
		return err
	}

	var content bytes.Buffer
	archive := tar.NewWriter(&content)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"ca.crt", p.ca},
		{"agent.crt", cfg.ServerCertPEM},
		{"agent.key", cfg.ServerKeyPEM},
		{"ready", nil},
	} {
		if err := archive.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o400, Size: int64(len(entry.data))}); err != nil {
			return err
		}
		if _, err := archive.Write(entry.data); err != nil {
			return err
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	return p.client.call(ctx, http.MethodPut, archivePath+"?path="+url.QueryEscape(tlsDir), content.Bytes(), nil)
}

// DeleteServer удаляет агент, затем его kernel, включая контейнеры, оставшиеся после сбоя.
func (p *Provider) DeleteServer(ctx context.Context, name string) error {
	id, ok := p.resourceOwner(name, serverKind)
	if !ok {
		return nil
	}
	if err := p.deleteOwned(ctx, "containers", serverKind, id); err != nil {
		return err
	}
	var kernels []resource
	filters := queryFilters(url.Values{"all": {"true"}}, scopeLabel+"="+p.scope, sessionLabel+"="+id.String(), kindLabel+"="+kernelKind)
	if err := p.client.call(ctx, http.MethodGet, "/containers/json"+filters, nil, &kernels); err != nil {
		return err
	}
	for _, kernel := range kernels {
		if kernel.Labels[scopeLabel] != p.scope || kernel.Labels[sessionLabel] != id.String() || kernel.Labels[kindLabel] != kernelKind {
			continue
		}
		if err := p.remove(ctx, "/containers/"+kernel.ID+"?force=true&v=true"); err != nil {
			return err
		}
	}
	return nil
}

// DeleteVolume удаляет постоянный workspace после удаления kernel и агента.
func (p *Provider) DeleteVolume(ctx context.Context, name string) error {
	id, ok := p.resourceOwner(name, volumeKind)
	if !ok {
		return nil
	}
	return p.deleteOwned(ctx, "volumes", volumeKind, id)
}

// DeletePort удаляет изолированную сеть kernel.
func (p *Provider) DeletePort(ctx context.Context, name string) error {
	id, ok := p.resourceOwner(name, portKind)
	if !ok {
		return nil
	}
	return p.deleteOwned(ctx, "networks", portKind, id)
}

// resourceOwner принимает только имена текущего провайдера и проверяет встроенный UUID.
func (p *Provider) resourceOwner(name, kind string) (uuid.UUID, bool) {
	parts := strings.Split(name, "-")
	if len(parts) != 9 {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(strings.Join(parts[3:8], "-"))
	return id, err == nil && id != uuid.Nil && resourceName(p.scope, id, kind) == name
}

// deleteOwned проверяет владение, прежде чем передать Docker запрос удаления.
func (p *Provider) deleteOwned(ctx context.Context, collection, kind string, id uuid.UUID) error {
	existing, err := p.inspectOwned(ctx, collection, kind, id)
	if errors.Is(err, errMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	path := "/" + collection + "/" + existing.ID
	switch collection {
	case "containers":
		path += "?force=true&v=true"
	case "volumes":
		path = "/volumes/" + existing.Name
	}
	return p.remove(ctx, path)
}

// remove считает уже удалённый Docker-объект успешно очищенным.
func (p *Provider) remove(ctx context.Context, path string) error {
	err := p.client.call(ctx, http.MethodDelete, path, nil, nil)
	if errors.Is(err, errMissing) {
		return nil
	}
	return err
}

// ListOwned читает сохранившиеся метки Docker для повторов и сверки сирот после перезапуска.
func (p *Provider) ListOwned(ctx context.Context) ([]usecase.CloudResource, error) {
	var containers, networks []resource
	var volumes struct{ Volumes []resource }
	scope := scopeLabel + "=" + p.scope
	for _, req := range []struct {
		path string
		out  any
	}{
		{"/containers/json" + queryFilters(url.Values{"all": {"true"}}, scope), &containers},
		{"/networks" + queryFilters(url.Values{}, scope), &networks},
		{"/volumes" + queryFilters(url.Values{}, scope), &volumes},
	} {
		if err := p.client.call(ctx, http.MethodGet, req.path, nil, req.out); err != nil {
			return nil, err
		}
	}
	var owned []usecase.CloudResource
	seen := make(map[string]bool)
	for _, group := range []struct {
		items []resource
		kind  string
	}{
		{containers, serverKind}, {networks, portKind}, {volumes.Volumes, volumeKind},
	} {
		for _, item := range group.items {
			id, err := uuid.Parse(item.Labels[sessionLabel])
			kind := item.Labels[kindLabel]
			if group.kind == serverKind && kind == kernelKind {
				kind = serverKind
			}
			if err != nil || id == uuid.Nil || item.Labels[scopeLabel] != p.scope || kind != group.kind {
				continue
			}
			name := resourceName(p.scope, id, kind)
			if !seen[name] {
				owned = append(owned, usecase.CloudResource{Kind: kind, ID: name, SessionID: id})
				seen[name] = true
			}
		}
	}
	return owned, nil
}
