// Package localdocker запускает отдельный gRPC-агент и kernel каждого локального окружения.
package localdocker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/config"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/domain"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/usecase"
	"github.com/google/uuid"
)

const (
	scopeLabel   = "ru.cellestial.local-runtime"
	sessionLabel = "ru.cellestial.local-session"
	kindLabel    = "ru.cellestial.local-kind"
	serverKind   = "server"
	volumeKind   = "volume"
	portKind     = "port"
	kernelKind   = "kernel"
)

// Provider заменяет cloud и настройку хоста локальными ресурсами одного Docker daemon.
type Provider struct {
	client                                                      client
	scope, network, agentImage, pythonImage, kernelDNS, version string
	port                                                        int
	ca                                                          []byte
}

type resource struct {
	ID, Name, Driver string
	Labels           map[string]string
	Config           struct{ Labels map[string]string }
	State            struct{ Running bool }
	NetworkSettings  struct {
		Networks map[string]struct{ IPAddress string }
	}
}

// New проверяет Docker и сеть Environments без создания ресурсов.
func New(ctx context.Context, cfg config.RuntimeConfig, port int, ca []byte, metrics ...*observability.HTTPClientMetrics) (*Provider, error) {
	p := &Provider{client: localClient(metrics...), scope: cfg.EnvName, network: cfg.LocalDockerNetwork, agentImage: cfg.LocalAgentImage,
		pythonImage: cfg.PythonImage, kernelDNS: cfg.KernelDNS, version: cfg.AgentVersion, port: port, ca: ca}
	var network resource
	if err := p.client.call(ctx, http.MethodGet, "/networks/"+url.PathEscape(p.network), nil, &network); err != nil {
		return nil, fmt.Errorf("inspect local runtime network: %w", err)
	}
	if network.Driver != "bridge" || network.Name == "bridge" {
		return nil, errors.New("local runtime requires a dedicated bridge")
	}
	return p, nil
}

// resourceName формирует стабильное имя из пространства стека, ID сессии и вида ресурса.
func resourceName(scope string, id uuid.UUID, kind string) string {
	hash := sha256.Sum256([]byte(scope))
	return fmt.Sprintf("cellestial-local-%x-%s-%s", hash[:8], id, kind)
}

// labels маркирует ресурс для проверки владения перед использованием и удалением.
func (p *Provider) labels(id uuid.UUID, kind string) map[string]string {
	return map[string]string{scopeLabel: p.scope, sessionLabel: id.String(), kindLabel: kind}
}

// EnsurePort создаёт изолированную сеть kernel и запускает ожидающий TLS агент.
// Docker назначает IP на управляющей сети при старте контейнера.
func (p *Provider) EnsurePort(ctx context.Context, env domain.Environment) (string, string, error) {
	id := env.SessionID
	port := resourceName(p.scope, id, portKind)
	if _, err := p.ensure(ctx, "networks", portKind, id, map[string]any{
		"Name": port, "Driver": "bridge", "EnableIPv6": false, "Labels": p.labels(id, portKind),
	}); err != nil {
		return "", "", err
	}
	volume, err := p.ensureWorkspace(ctx, id)
	if err != nil {
		return port, "", err
	}
	agent, err := p.ensureAgent(ctx, id, port, volume)
	if err != nil {
		return port, "", err
	}
	if !agent.State.Running {
		if err := p.client.call(ctx, http.MethodPost, "/containers/"+agent.ID+"/start", nil, nil); err != nil {
			return port, "", err
		}
		if err := p.client.call(ctx, http.MethodGet, "/containers/"+agent.ID+"/json", nil, &agent); err != nil {
			return port, "", err
		}
	}
	ip := agent.NetworkSettings.Networks[p.network].IPAddress
	if address, err := netip.ParseAddr(ip); err != nil || !address.Is4() || !agent.State.Running {
		return port, "", errors.New("local agent has no IPv4 address")
	}
	return port, ip, nil
}

// EnsureVolume возвращает постоянный workspace уже подготовленного окружения.
func (p *Provider) EnsureVolume(ctx context.Context, env domain.Environment) (string, error) {
	volume, err := p.ensureWorkspace(ctx, env.SessionID)
	return volume.Name, err
}

// EnsureServer возвращает контейнер, независимо от числа попыток подготовки.
func (p *Provider) EnsureServer(ctx context.Context, env domain.Environment, _ string) (string, error) {
	if _, err := p.inspectOwned(ctx, "containers", serverKind, env.SessionID); err != nil {
		return "", err
	}
	return resourceName(p.scope, env.SessionID, serverKind), nil
}

// ensureWorkspace создаёт том с общим для агента и kernel каталогом data.
func (p *Provider) ensureWorkspace(ctx context.Context, id uuid.UUID) (resource, error) {
	return p.ensure(ctx, "volumes", volumeKind, id, map[string]any{
		"Name": resourceName(p.scope, id, volumeKind), "Driver": "local", "Labels": p.labels(id, volumeKind),
	})
}

// ensureAgent готовит Docker-контейнер, который ждёт персональный сертификат.
func (p *Provider) ensureAgent(ctx context.Context, id uuid.UUID, kernelNetwork string, volume resource) (resource, error) {
	if volume.Driver != "local" {
		return resource{}, errors.New("local workspace requires a local Docker volume")
	}
	return p.ensure(ctx, "containers", serverKind, id, map[string]any{
		"Image":  p.agentImage,
		"Labels": p.labels(id, serverKind),
		"Env": []string{
			"KERNEL_NETWORK=" + kernelNetwork, "KERNEL_DNS=" + p.kernelDNS, "PYTHON_IMAGE=" + p.pythonImage,
			"WORKSPACE_PATH=/workspace", "KERNEL_WORKSPACE_VOLUME=" + volume.Name,
			"LOCAL_RUNTIME_SCOPE=" + p.scope, "LOCAL_RUNTIME_SESSION=" + id.String(), "VERSION=" + p.version,
			"GRPC_ADDR=0.0.0.0:" + strconv.Itoa(p.port), "ADMIN_ADDR=127.0.0.1:9091",
		},
		"HostConfig": map[string]any{
			"NetworkMode": p.network, "Init": true,
			"Binds":         []string{"/var/run/docker.sock:/var/run/docker.sock", volume.Name + ":/workspace"},
			"RestartPolicy": map[string]any{"Name": "unless-stopped"},
		},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{
			p.network: map[string]any{}, kernelNetwork: map[string]any{},
		}},
	})
}

// inspectOwned исключает использование чужого контейнера, тома или сети с совпавшим именем.
func (p *Provider) inspectOwned(ctx context.Context, collection, kind string, id uuid.UUID) (resource, error) {
	name := resourceName(p.scope, id, kind)
	path := "/" + collection + "/" + name
	if collection == "containers" {
		path += "/json"
	}
	var existing resource
	if err := p.client.call(ctx, http.MethodGet, path, nil, &existing); err != nil {
		return resource{}, err
	}
	labels := existing.Labels
	if collection == "containers" {
		labels = existing.Config.Labels
	}
	for key, value := range p.labels(id, kind) {
		if labels[key] != value {
			return resource{}, fmt.Errorf("local runtime resource name collision for %s: %w", kind, usecase.ErrCloudPermanent)
		}
	}
	return existing, nil
}

// ensure повторно находит ресурс после конфликта имени или потерянного ответа на создание.
func (p *Provider) ensure(ctx context.Context, collection, kind string, id uuid.UUID, input any) (resource, error) {
	existing, err := p.inspectOwned(ctx, collection, kind, id)
	if !errors.Is(err, errMissing) {
		return existing, err
	}
	path := "/" + collection + "/create"
	if collection == "containers" {
		path += "?name=" + resourceName(p.scope, id, kind)
	}
	if err := p.client.call(ctx, http.MethodPost, path, input, nil); err != nil && !errors.Is(err, errConflict) {
		return resource{}, err
	}
	return p.inspectOwned(ctx, collection, kind, id)
}
