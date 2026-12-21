package workspace

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strings"
	"time"

	environmentsv1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/environments/v1"
	filesv1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/files/v1"
	identityv1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/identity/v1"
	workspacev1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/workspace/v1"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing/yookassa"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/lifecycle"
	mcphttp "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	mcppostgres "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth/postgres"
	mcptools "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/tools"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/migration"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/cursor"
	notebookidentity "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/identityrpc"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/ipynb"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/pdf"
	notebookpostgres "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/adapters/postgres"
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	notebookevents "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/events"
	notebooks "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/observability"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/environmentsrpc"
	sessionpostgres "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/adapters/postgres"
	sessiongrpc "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/grpc"
	sessiondelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
	sessions "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/usecase"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/storage/workspaceevents"
	httptransport "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/middleware"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/security"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/mtls"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/rpc"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
)

const serviceName = "workspace"

// Run открывает HTTP, gRPC health и admin Workspace. Миграции выполняются владельцем отдельно.
func Run(ctx context.Context, c Config, logger *slog.Logger) (err error) {
	verify, err := loadAccessVerifier(c.AccessPublicKeyFile)
	if err != nil {
		return err
	}
	pg, err := pgxpool.ParseConfig(c.DatabaseURL)
	if err != nil {
		return errors.New("invalid Workspace database configuration")
	}
	pg.ConnConfig.Tracer = observability.PostgresTracer{}
	pool, err := pgxpool.NewWithConfig(ctx, pg)
	if err != nil {
		return errors.New("cannot initialize Workspace database")
	}
	defer func() {
		if !errors.Is(err, lifecycle.ErrDrainTimeout) {
			pool.Close()
		}
	}()
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = migration.CheckCompatible(startup, pool, migration.Workspace)
	cancel()
	if err != nil {
		return err
	}
	registry := lifecycle.Registry(serviceName, c.Version, pool)
	rpcMetrics := rpc.NewMetrics(registry)
	httpMetrics := middleware.NewHTTPMetrics(registry)
	identity, err := client(c, c.IdentityAddr, "identity", 2*time.Second, logger, rpcMetrics)
	if err != nil {
		return err
	}
	defer func() {
		if !errors.Is(err, lifecycle.ErrDrainTimeout) {
			_ = identity.Close()
		}
	}()
	environments, err := client(c, c.EnvironmentsAddr, "environments", 5*time.Second, logger, rpcMetrics)
	if err != nil {
		return err
	}
	defer func() {
		if !errors.Is(err, lifecycle.ErrDrainTimeout) {
			_ = environments.Close()
		}
	}()
	store := sessionpostgres.New(pool)
	control := environmentsrpc.NewControl(environmentsv1.NewControlClient(environments))
	agent := environmentsrpc.NewAgent(environmentsv1.NewSessionAgentClient(environments))
	users := notebookidentity.NewUsers(identityv1.NewUsersClient(identity))
	// OnlineConf принимает Workspace по mTLS с сертификатом этого сервиса.
	onlineConfTLS, err := mtls.ClientConfig(c.TLS, "onlineconf.internal.cellestial.ru")
	if err != nil {
		return err
	}
	onlineConfURL := strings.TrimRight(c.OnlineConfURL, "/")
	onlineConfMetrics := observability.NewHTTPClientMetrics(registry)
	readConfig := productconfig.NewReader(onlineConfURL, c.OnlineConfKey, onlineConfTLS, onlineConfMetrics)
	readScope := productconfig.NewScopeReader(onlineConfURL, productconfig.WorkspaceKeyHeader, c.OnlineConfKey, onlineConfTLS, onlineConfMetrics)
	key := []byte(c.CursorKey)
	var pdfRenderer notebooks.PDFRenderer
	if c.NotebookPDFSocket != "" {
		pdfRenderer = pdf.NewRenderer(c.NotebookPDFSocket)
	}
	pdfExport := notebooks.WithPDFExport(pdfRenderer, func() (notebooks.PDFBuffer, error) {
		return pdf.NewTempBuffer()
	})
	bookStore := notebookpostgres.NewNotebookRepository(pool)
	books := notebooks.NewNotebookUsecase(bookStore, store, cursor.New(key),
		notebooks.WithCellLimit(func(ctx context.Context) (int, error) {
			settings, readErr := readConfig(ctx)
			return settings.MaxCells, readErr
		}), notebooks.WithImportDecoder(ipynb.DecodeImport), notebooks.WithImportStream(ipynb.DecodeImportStream), notebooks.WithExport(ipynb.EncodeDocumentStream), notebooks.WithCommentCursor(cursor.NewCommentCodec(key)), notebooks.WithUsers(users), pdfExport)
	runtime := sessions.NewService(store, nil, agent).WithRunAll(func(ctx context.Context) (bool, error) {
		view, readErr := readScope(ctx)
		if readErr != nil {
			return false, readErr
		}
		enabled, found, flagErr := view.Flag("workspace.notebook_run_all")
		if flagErr != nil {
			return false, productconfig.ErrUnavailable
		}
		return !found || enabled, nil
	})
	worker := sessions.NewWorker(store, control, agent, nil)
	files := sessions.NewWorkspaceFiles(store, environmentsrpc.NewFiles(filesv1.NewFilesClient(environments)))
	eventStore := workspaceevents.New(pool)
	eventService := notebookevents.New(bookStore, store, files, eventStore, key, 15*time.Second)
	streamContext, stopStreams := context.WithCancel(ctx)
	defer stopStreams()
	billingSettings := c.Billing
	if c.WorkersPaused {
		billingSettings = billing.Settings{}
	}
	handlers := httptransport.WorkspaceHandlers{
		NotebookHandler: notebookdelivery.NewHandler(books),
		RuntimeHandler:  sessiondelivery.NewHandler(runtime).WithBilling(store, environmentsrpc.NewBilling(control, agent), key).WithSubscriptions(store, billingSettings),
		Files:           sessiondelivery.NewWorkspaceFileHandler(files),
		Events:          httptransport.NewNotebookEventsHandler(streamContext, eventService, c.HTTPTimeout),
	}
	var oauthStore *mcppostgres.Store
	if c.MCP.Origin != "" {
		oauthStore = mcppostgres.New(pool)
		lookupNotebook := func(ctx context.Context, notebookID, userID int64) (string, bool, error) {
			name, owner, lookupErr := bookStore.ReadableIdentity(ctx, notebookID, userID)
			if errors.Is(lookupErr, notebooks.ErrNotebookNotFound) {
				lookupErr = oauth.ErrNotFound
			}
			return name, owner, lookupErr
		}
		oauthService := oauth.NewService(c.MCP, oauthStore, lookupNotebook, nil)
		mcpBooks := struct {
			*notebookpostgres.NotebookRepository
			*notebooks.NotebookUsecase
		}{bookStore, books}
		handlers.MCP = mcphttp.NewHandler(c.MCP, oauthService, mcptools.NewRegistry(mcpBooks, lookupNotebook, runtime), logger, c.Version)
		handlers.MCPPrivate = mcphttp.NewConsentHandler(httptransport.BaseURL+"/mcp", oauthService, security.AuthenticateWorkspace(verify), logger)
	}
	api, err := httptransport.NewWorkspaceRouter(handlers, verify, c.BFFKey, httpObserver(registry), httpMetrics)
	if err != nil {
		return err
	}
	httpTLS, err := mtls.HTTPServerConfig(c.TLS, "bff.internal.cellestial.ru")
	if err != nil {
		return err
	}
	httpServer := &http.Server{
		Handler: boundHTTP(activeHTTP(registry, api), c.HTTPTimeout), TLSConfig: httpTLS, ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout: c.HTTPTimeout, WriteTimeout: c.HTTPTimeout, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
	}
	httpServer.RegisterOnShutdown(stopStreams)
	rpcTLS, err := mtls.ServerConfig(c.TLS)
	if err != nil {
		return err
	}
	healthServer := health.NewServer()
	ready := lifecycle.NewReadiness(healthServer)
	peers := []string{"identity.internal.cellestial.ru", "probe.internal.cellestial.ru"}
	options := rpc.ServerOptions(rpc.UnaryConfig{
		Logger: logger, Service: serviceName, Version: c.Version, Timeout: 5 * time.Second,
		AllowedPeers: map[string][]string{
			healthv1.Health_Check_FullMethodName: peers, healthv1.Health_Watch_FullMethodName: peers,
			workspacev1.UserCleanup_BeginUserCleanup_FullMethodName: {"identity.internal.cellestial.ru"},
			workspacev1.UserCleanup_GetUserCleanup_FullMethodName:   {"identity.internal.cellestial.ru"},
		},
		Metrics: rpcMetrics,
	})
	rpcServer := grpc.NewServer(append(options, grpc.Creds(credentials.NewTLS(rpcTLS)))...)
	healthv1.RegisterHealthServer(rpcServer, healthServer)
	workspacev1.RegisterUserCleanupServer(rpcServer, sessiongrpc.NewUserCleanup(store))
	probe := func(ctx context.Context) error {
		return ready.Poll(ctx, func(check context.Context) bool {
			return pool.Ping(check) == nil && serving(check, identity) && serving(check, environments)
		})
	}
	background := []func(context.Context) error{probe, queueMetrics(registry, pool)}
	if !c.WorkersPaused {
		background = append(background, worker.Run, maintainNotebookEvents(registry, eventStore, logger))
		if oauthStore != nil {
			background = append(background, maintainMCPGrants(oauthStore, logger))
		}
	}
	endpoints := []lifecycle.Endpoint{
		lifecycle.HTTP(c.HTTPAddr, httpServer), lifecycle.RPC(c.GRPCAddr, rpcServer), lifecycle.HTTP(c.AdminAddr, lifecycle.Admin(ready, registry, httpMetrics)),
	}
	if billingSettings.Shop != "" {
		payments := billing.Worker{Store: store, Provider: yookassa.New(billingSettings.Shop, c.YooKassaKey, logger), Settings: billingSettings, Logger: logger}
		background = append(background, payments.Run)
		if c.YooKassaWebhookAddr != "" {
			notifications := middleware.RequestID(middleware.ObserveHTTP(middleware.Recover(yookassa.Notifications(payments.ReconcileNotification)), httpObserver(registry), httpMetrics, func(r *http.Request) string {
				if r.URL.Path == "/webhooks/yookassa" {
					return "/webhooks/yookassa"
				}
				return ""
			}))
			endpoints = append(endpoints, lifecycle.HTTP(c.YooKassaWebhookAddr, &http.Server{Handler: notifications, ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}))
		}
	}
	return lifecycle.Run(ctx, c.ShutdownTimeout, endpoints, ready.Stop, background...)
}

// client выбирает перечень повторяемых операций, не включая управление kernel.
func client(c Config, address, service string, timeout time.Duration, logger *slog.Logger, rpcMetrics *rpc.Metrics) (*grpc.ClientConn, error) {
	methods := map[string]rpc.MethodPolicy{healthv1.Health_Check_FullMethodName: {Retry: true}}
	switch service {
	case "identity":
		for _, method := range []string{identityv1.Users_BatchGetUsers_FullMethodName, identityv1.Users_BatchResolveUsers_FullMethodName} {
			methods[method] = rpc.MethodPolicy{Retry: true}
		}
	case "environments":
		for _, method := range []string{environmentsv1.Control_RequestCreate_FullMethodName, environmentsv1.Control_GetEnvironment_FullMethodName,
			environmentsv1.Control_RequestDelete_FullMethodName, environmentsv1.SessionAgent_Health_FullMethodName, filesv1.Files_Check_FullMethodName} {
			methods[method] = rpc.MethodPolicy{Retry: true}
		}
		for _, method := range []string{
			environmentsv1.SessionAgent_Execute_FullMethodName, environmentsv1.SessionAgent_GetExecution_FullMethodName,
			environmentsv1.SessionAgent_ReadEvents_FullMethodName, environmentsv1.SessionAgent_InspectVariables_FullMethodName,
		} {
			methods[method] = rpc.MethodPolicy{StreamTimeout: 60 * time.Second}
		}
		for _, method := range []string{environmentsv1.SessionAgent_Activity_FullMethodName, environmentsv1.SessionAgent_Drain_FullMethodName,
			environmentsv1.SessionAgent_Stop_FullMethodName, environmentsv1.SessionAgent_Interrupt_FullMethodName,
			filesv1.Files_Command_FullMethodName, filesv1.Files_CloseSocket_FullMethodName,
			environmentsv1.SessionAgent_Restart_FullMethodName, environmentsv1.SessionAgent_StopExecutions_FullMethodName} {
			methods[method] = rpc.MethodPolicy{}
		}
		methods[filesv1.Files_Subscribe_FullMethodName] = rpc.MethodPolicy{StreamTimeout: 30 * time.Second}
		methods[filesv1.Files_Upload_FullMethodName] = rpc.MethodPolicy{StreamTimeout: 30 * time.Second}
		methods[filesv1.Files_Download_FullMethodName] = rpc.MethodPolicy{StreamTimeout: 2 * time.Hour}

	}
	options, err := rpc.ClientOptions(rpc.ClientConfig{
		TLS: c.TLS, ServerName: service + ".internal.cellestial.ru", Service: serviceName, Version: c.Version,
		Timeout: timeout, Logger: logger, Methods: methods, Metrics: rpcMetrics,
	})
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(address, options...)
}

// serving проверяет готовность удалённого сервиса через тот же mTLS клиент.
func serving(ctx context.Context, conn *grpc.ClientConn) bool {
	value, err := healthv1.NewHealthClient(conn).Check(ctx, &healthv1.HealthCheckRequest{})
	return err == nil && value.GetStatus() == healthv1.HealthCheckResponse_SERVING
}

// boundHTTP применяет общий deadline и отдельный бюджет потокового скачивания.
func boundHTTP(next http.Handler, timeout time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httptransport.IsNotebookEventsRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		budget := timeout
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/runtime-sessions/") &&
			strings.Contains(r.URL.Path, "/workspace/transfers/") && strings.HasSuffix(r.URL.Path, "/download") {
			budget = 2 * time.Hour
		}
		ctx, cancel := context.WithTimeout(r.Context(), budget)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// httpObserver использует шаблоны router и конечный набор HTTP-методов.
func httpObserver(reg *prometheus.Registry) func(string, string, int, time.Duration) {
	books := prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: serviceName, Name: "notebook_operations_total", Help: "Notebook operation outcomes."},
		[]string{"method", "route", "outcome"})
	reg.MustRegister(books)
	return func(method, route string, code int, _ time.Duration) {
		if strings.HasPrefix(route, "/api/v1/notebooks") {
			outcome := "success"
			if code >= 500 {
				outcome = "failure"
			} else if code >= 400 {
				outcome = "rejected"
			}
			books.WithLabelValues(method, route, outcome).Inc()
		}
	}
}

// activeHTTP считает текущие запросы в том числе при backpressure скачивания.
func activeHTTP(reg *prometheus.Registry, next http.Handler) http.Handler {
	active := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: serviceName, Name: "http_active", Help: "Active HTTP calls."})
	reg.MustRegister(active)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.Inc()
		defer active.Dec()
		next.ServeHTTP(w, r)
	})
}

// maintainNotebookEvents ограниченно очищает журналы, переживая временную недоступность БД.
func maintainNotebookEvents(reg *prometheus.Registry, store *workspaceevents.Store, logger *slog.Logger) func(context.Context) error {
	oldest := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: serviceName, Name: "notebook_events_oldest_seconds",
		Help: "Age of the oldest retained notebook event.",
	})
	reg.MustRegister(oldest)
	return func(ctx context.Context) error {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case now := <-ticker.C:
				if err := store.Prune(ctx, now.Add(-24*time.Hour)); err != nil && ctx.Err() == nil {
					logger.Warn("notebook event retention failed")
				}
				age, err := store.OldestAgeSeconds(ctx, time.Now())
				if err == nil {
					oldest.Set(age)
				} else if ctx.Err() == nil {
					logger.Warn("notebook event retention metric unavailable")
				}
			}
		}
	}
}

func maintainMCPGrants(store *mcppostgres.Store, logger *slog.Logger) func(context.Context) error {
	return func(ctx context.Context) error {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case now := <-ticker.C:
				if err := store.Cleanup(ctx, now); err != nil && ctx.Err() == nil {
					logger.Warn("mcp grant retention failed")
				}
			}
		}
	}
}
