// Package runtime собирает модуль создания VPS пользовательских сессий.
package runtime

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/config"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/agent"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/agentrpc"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/ansible"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/fake"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/localdocker"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/openstack"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/pki"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/postgres"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/adapters/sessionagent"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/smoke"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtime/usecase"
	sessionusecase "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	workerLease    = 60 * time.Second
	workerPoll     = 2 * time.Second
	fakeCloudDelay = 200 * time.Millisecond
	artifactsEnv   = "RUNTIME_ARTIFACTS_DIR"
	artifactsBase  = "/app"
)

// systemClock использует часы хоста для production-воркера.
type systemClock struct{}

// Now возвращает текущее системное время для runtime.
func (systemClock) Now() time.Time { return time.Now() }

// runtimeAgentClient объединяет операции подготовки агента и пользовательской сессии.
type runtimeAgentClient interface {
	usecase.AgentClient
	sessionagent.Client
}

var (
	_ runtimeAgentClient          = (*agent.Client)(nil)
	_ runtimeAgentClient          = (*fake.Agent)(nil)
	_ sessionusecase.SessionAgent = (*sessionagent.Gateway)(nil)
)

// parts хранит собранные адаптеры и общие настройки для Build и smoke.
type parts struct {
	cfg   config.RuntimeConfig
	repo  *postgres.Repository
	cloud usecase.CloudProvider
	host  usecase.HostConfigurator
	ag    runtimeAgentClient
	exec  smoke.Executor
	sec   usecase.Secrets
}

// worker создаёт воркер с заданными владельцем и lease.
func (p parts) worker(owner string, lease time.Duration) *usecase.Worker {
	return p.workerWithAgent(owner, lease, p.ag, nil)
}

// workerWithAgent использует заданный транспорт provisioning, сохраняя cloud и хранилище.
func (p parts) workerWithAgent(owner string, lease time.Duration, agent usecase.AgentClient, grpcSettings *usecase.AgentGRPCSettings) *usecase.Worker {
	cfg := p.cfg
	return usecase.NewWorker(p.repo, p.repo, p.repo, p.cloud, p.host, agent, p.sec, systemClock{}, usecase.WorkerSettings{
		AgentGRPC:   grpcSettings,
		Owner:       owner,
		Concurrency: cfg.MaxConcurrentOps, Lease: lease, PollInterval: workerPoll,
		ReconcileInterval: cfg.ReconcileInterval, StartupTimeout: cfg.StartupTimeout,
		AnsibleTimeout: cfg.AnsibleTimeout, DrainTimeout: cfg.DrainTimeout, DeleteTimeout: cfg.DeleteTimeout,
		PythonImage: cfg.PythonImage, KernelDNS: cfg.KernelDNS,
		BlockedPublicIPs: cfg.BlockedPublicIPs, EnvName: cfg.EnvName,
		PoolSize: cfg.WarmPoolSize, ImageID: cfg.ImageID, AgentVersion: cfg.AgentVersion,
	})
}

// newService собирает прикладной сервис управления окружениями.
func newService(repo *postgres.Repository, cfg config.RuntimeConfig) *usecase.Service {
	return usecase.NewService(repo, serviceSettings(cfg))
}

// serviceSettings возвращает разрешённые профили и лимит окружений.
func serviceSettings(cfg config.RuntimeConfig) usecase.Settings {
	return usecase.Settings{MaxActive: cfg.MaxActive, AgentVersion: cfg.AgentVersion, Profiles: map[string]bool{"default": true}}
}

// Independent содержит компоненты Environments от схемы БД до provisioning worker.
type Independent struct {
	ResourceSize func(context.Context, string) (int, int64, error)
	Control      *usecase.IntentService
	Targets      usecase.AgentTargets
	Worker       *usecase.Worker
}

// BuildIndependent сохраняет исходный provisioning, переводя команды хоста на gRPC.
func BuildIndependent(ctx context.Context, cfg config.RuntimeConfig, pool *pgxpool.Pool, dialer *agentrpc.Dialer, agentPort int, metrics ...*observability.HTTPClientMetrics) (Independent, error) {
	if cfg.Provider == "fake" {
		p, err := assemble(ctx, cfg, pool)
		if err != nil {
			return Independent{}, err
		}
		return Independent{Control: usecase.NewIntentService(p.repo, newService(p.repo, cfg), serviceSettings(cfg)), Targets: p.repo, Worker: p.worker(ownerName(), workerLease)}, nil
	}
	p := parts{cfg: cfg, repo: postgres.NewRepository(pool)}
	var monitoringCA []byte
	var issueCertificate func(string, string) ([]byte, []byte, error)
	switch cfg.Provider {
	case "local-docker":
		caCert, err := os.ReadFile(cfg.TLSCACertFile)
		if err != nil {
			return Independent{}, fmt.Errorf("runtime: read local agent CA: %w", err)
		}
		caKey, err := os.ReadFile(cfg.TLSCAKeyFile)
		if err != nil {
			return Independent{}, fmt.Errorf("runtime: read local agent CA key: %w", err)
		}
		secrets, err := pki.New(cfg.SecretsKey, caCert, caKey, systemClock{})
		if err != nil {
			return Independent{}, err
		}
		provider, err := localdocker.New(ctx, cfg, agentPort, caCert, metrics...)
		if err != nil {
			return Independent{}, err
		}
		p.cloud, p.host, p.sec = provider, provider, secrets
		issueCertificate = secrets.IssueAgentCertificate
	case "openstack":
		if cfg.MonitoringClientCAFile != "" {
			var err error
			monitoringCA, err = os.ReadFile(cfg.MonitoringClientCAFile)
			if err != nil || !x509.NewCertPool().AppendCertsFromPEM(monitoringCA) {
				return Independent{}, errors.New("runtime: cannot load monitoring client CA")
			}
		}
		adapters, err := buildOpenStack(ctx, cfg, systemClock{}, true, metrics...)
		if err != nil {
			return Independent{}, err
		}
		p.cloud, p.host, p.sec = adapters.cloud, adapters.host, adapters.secrets
		issueCertificate = adapters.secrets.IssueAgentCertificate
	default:
		return Independent{}, errors.New("runtime: invalid provider")
	}
	transport := &usecase.AgentGRPCSettings{
		IssueCertificate: issueCertificate, JobFence: p.repo.AgentJobFence,
		MonitoringScraperIP: cfg.MonitoringScraperIP, MonitoringClientCA: monitoringCA,
	}
	worker := p.workerWithAgent(ownerName(), workerLease, agentrpc.NewProvisioning(dialer), transport)
	result := Independent{Control: usecase.NewIntentService(p.repo, newService(p.repo, cfg), serviceSettings(cfg)), Targets: p.repo, Worker: worker}
	if sizes, ok := p.cloud.(interface {
		ResourceSize(context.Context, string) (int, int64, error)
	}); ok {
		result.ResourceSize = sizes.ResourceSize
	}
	return result, nil
}

// assemble создаёт адаптеры по cfg.Provider.
func assemble(ctx context.Context, cfg config.RuntimeConfig, pool *pgxpool.Pool) (parts, error) {
	p := parts{cfg: cfg, repo: postgres.NewRepository(pool)}
	clock := systemClock{}
	switch cfg.Provider {
	case "fake":
		caCert, caKey, err := throwawayCA()
		if err != nil {
			return parts{}, fmt.Errorf("runtime: fake CA: %w", err)
		}
		if p.sec, err = pki.New(cfg.SecretsKey, caCert, caKey, clock); err != nil {
			return parts{}, fmt.Errorf("runtime: secrets: %w", err)
		}
		c, h, a := fake.New(fakeCloudDelay)
		p.cloud, p.host, p.ag, p.exec = c, h, a, a
	case "openstack":
		osa, err := buildOpenStack(ctx, cfg, clock, false)
		if err != nil {
			return parts{}, err
		}
		p.cloud, p.host, p.ag, p.exec, p.sec = osa.cloud, osa.host, osa.agent, osa.agent, osa.secrets
	default:
		return parts{}, fmt.Errorf("runtime: unknown provider %q", cfg.Provider)
	}
	return p, nil
}

// ownerName создаёт идентификатор владельца фоновых задач.
func ownerName() string {
	name, _ := os.Hostname()
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	return fmt.Sprintf("%s-%x", name, suffix)
}

// Module использует одни и те же адаптеры и секреты для provisioning и сессий.
type Module struct {
	// Environments Сервис создания, чтения и удаления окружений.
	Environments usecase.EnvironmentService
	// Worker Фоновый обработчик сервиса окружений.
	Worker *usecase.Worker
	// Agent Внутренний доступ к агенту подготовленного окружения.
	Agent sessionusecase.SessionAgent
}

// Build собирает runtime с обязательным воркером выбранного провайдера.
func Build(ctx context.Context, cfg config.RuntimeConfig, pool *pgxpool.Pool) (Module, error) {
	p, err := assemble(ctx, cfg, pool)
	if err != nil {
		return Module{}, err
	}
	return Module{Environments: newService(p.repo, cfg), Worker: p.worker(ownerName(), workerLease), Agent: sessionagent.New(p.repo, p.sec, p.ag)}, nil
}

// BuildSmokeDeps собирает зависимости runtime-smoke; cleanup удаляет
// рабочий подкаталог smoke.
func BuildSmokeDeps(ctx context.Context, cfg config.RuntimeConfig, pool *pgxpool.Pool) (smoke.Deps, func(), error) {
	// Свой подкаталог RUNTIME_WORK_DIR/smoke-<random>: ansible.New чистит устаревшие каталоги
	// операций в рабочем каталоге и не должен задеть каталоги работающего API.
	if err := os.MkdirAll(cfg.WorkDir, 0o700); err != nil {
		return smoke.Deps{}, nil, fmt.Errorf("runtime: create work dir: %w", err)
	}
	dir, err := os.MkdirTemp(cfg.WorkDir, "smoke-")
	if err != nil {
		return smoke.Deps{}, nil, fmt.Errorf("runtime: create smoke work dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	cfg.WorkDir = dir
	p, err := assemble(ctx, cfg, pool)
	if err != nil {
		cleanup()
		return smoke.Deps{}, nil, err
	}
	return smoke.Deps{
		Service: newService(p.repo, cfg), Repo: p.repo, Secrets: p.sec, Agent: p.exec, Cloud: p.cloud,
		NewWorker: p.worker,
	}, cleanup, nil
}

// openStackAdapters — конкретные адаптеры боевого режима.
type openStackAdapters struct {
	cloud   *openstack.Provider
	host    *ansible.Runner
	agent   *agent.Client
	secrets *pki.Secrets
}

// buildOpenStack связывает провайдера, конфигуратор, mTLS-клиент и секреты.
func buildOpenStack(ctx context.Context, cfg config.RuntimeConfig, clock usecase.Clock, grpcAgent bool, metrics ...*observability.HTTPClientMetrics) (openStackAdapters, error) {
	read := func(path string) ([]byte, error) {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("runtime: read %s: %w", filepath.Base(path), err)
		}
		return b, nil
	}
	caCert, err := read(cfg.TLSCACertFile)
	if err != nil {
		return openStackAdapters{}, err
	}
	caKey, err := read(cfg.TLSCAKeyFile)
	if err != nil {
		return openStackAdapters{}, err
	}
	sec, err := pki.New(cfg.SecretsKey, caCert, caKey, clock)
	if err != nil {
		return openStackAdapters{}, fmt.Errorf("runtime: secrets: %w", err)
	}
	var ag *agent.Client
	if !grpcAgent {
		clientCert, certErr := read(cfg.TLSClientCertFile)
		if certErr != nil {
			return openStackAdapters{}, certErr
		}
		clientKey, keyErr := read(cfg.TLSClientKeyFile)
		if keyErr != nil {
			return openStackAdapters{}, keyErr
		}
		ag, err = agent.New(caCert, clientCert, clientKey)
		if err != nil {
			return openStackAdapters{}, fmt.Errorf("runtime: agent client: %w", err)
		}
	}
	art, playbook, err := artifacts(cfg.TLSCACertFile)
	if err != nil {
		return openStackAdapters{}, err
	}
	if grpcAgent {
		art.AgentService = filepath.Join(filepath.Dir(art.AgentService), "cellestial-agent-grpc.service")
		if _, err = os.Stat(art.AgentService); err != nil {
			return openStackAdapters{}, errors.New("runtime: missing gRPC agent systemd unit")
		}
	}
	host, err := ansible.New(cfg.WorkDir, playbook, cfg.SSHPrivateKeyFile, cfg.SSHUser, "ansible-playbook", art)
	if err != nil {
		return openStackAdapters{}, fmt.Errorf("runtime: ansible: %w", err)
	}
	cloud, err := openstack.New(ctx, cfg, metrics...)
	if err != nil {
		return openStackAdapters{}, fmt.Errorf("runtime: openstack: %w", err)
	}
	return openStackAdapters{cloud: cloud, host: host, agent: ag, secrets: sec}, nil
}

// artifacts проверяет пути пакета агента и плейбука, нужных для подготовки VPS.
func artifacts(caCertFile string) (ansible.Artifacts, string, error) {
	base := os.Getenv(artifactsEnv)
	if base == "" {
		base = artifactsBase
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return ansible.Artifacts{}, "", fmt.Errorf("runtime: artifacts dir: %w", err)
	}
	caAbs, err := filepath.Abs(caCertFile)
	if err != nil {
		return ansible.Artifacts{}, "", fmt.Errorf("runtime: CA cert path: %w", err)
	}
	agentDir := filepath.Join(base, "agent")
	wheels, err := filepath.Glob(filepath.Join(agentDir, "cellestial_agent-*.whl"))
	if err != nil || len(wheels) != 1 {
		return ansible.Artifacts{}, "", fmt.Errorf("runtime: expected exactly one cellestial_agent-*.whl in %s, found %d", agentDir, len(wheels))
	}
	art := ansible.Artifacts{
		AgentWheel:           wheels[0],
		AgentWheelSHA256File: wheels[0] + ".sha256",
		AgentRequirements:    filepath.Join(agentDir, "requirements.txt"),
		AgentService:         filepath.Join(agentDir, "cellestial-agent.service"),
		CACertFile:           caAbs,
	}
	for _, p := range []string{art.AgentWheelSHA256File, art.AgentRequirements, art.AgentService} {
		if _, err := os.Stat(p); err != nil {
			return ansible.Artifacts{}, "", fmt.Errorf("runtime: artifact %s: %w", filepath.Base(p), err)
		}
	}
	return art, filepath.Join(base, "deploy", "runtime", "prepare.yml"), nil
}

// throwawayCA создаёт одноразовый CA в памяти для RUNTIME_PROVIDER=fake.
func throwawayCA() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "cellestial-fake-ca"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), nil
}
