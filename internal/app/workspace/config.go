// Package workspace собирает HTTP API блокнотов и workers пользовательских runtime-сессий.
package workspace

import (
	"errors"
	"log/slog"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/billing/yookassa"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/mcp/oauth"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/mtls"
)

// Config содержит только зависимости Workspace и адреса двух удалённых сервисов.
type Config struct {
	OnlineConfURL, OnlineConfKey            string
	HTTPAddr, GRPCAddr, AdminAddr           string
	IdentityAddr, EnvironmentsAddr          string
	AccessPublicKeyFile                     string
	NotebookPDFSocket                       string
	DatabaseURL, BFFKey, CursorKey, Version string
	TLS                                     mtls.Config
	LogLevel                                slog.Level
	HTTPTimeout, ShutdownTimeout            time.Duration
	WorkersPaused                           bool
	Billing                                 billing.Settings
	YooKassaKey, YooKassaWebhookAddr        string
	MCP                                     oauth.Config
}

// LoadConfig читает отдельный ключ подписи cursor и сертификат Workspace.
func LoadConfig(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, fallback string) string {
		if value, ok := lookup(key); ok {
			return value
		}
		return fallback
	}
	c := Config{
		HTTPAddr: get("HTTP_ADDR", ":8080"), GRPCAddr: get("GRPC_ADDR", ":9090"), AdminAddr: get("ADMIN_ADDR", ":9091"),
		AccessPublicKeyFile: get("ACCESS_TOKEN_PUBLIC_KEY_FILE", ""), IdentityAddr: get("IDENTITY_GRPC_ADDR", ""), EnvironmentsAddr: get("ENVIRONMENTS_GRPC_ADDR", ""),
		OnlineConfURL: get("ONLINECONF_URL", ""), OnlineConfKey: get("ONLINECONF_WORKSPACE_KEY", ""),
		NotebookPDFSocket: get("NOTEBOOK_PDF_SOCKET", ""),
		DatabaseURL:       get("DATABASE_URL", ""), BFFKey: get("BFF_API_KEY", ""), CursorKey: get("WORKSPACE_CURSOR_KEY", ""), Version: get("VERSION", "local"),
		TLS: mtls.Config{CertFile: get("TLS_CERT_FILE", ""), KeyFile: get("TLS_KEY_FILE", ""), CAFile: get("TLS_CA_FILE", "")},
	}
	c.MCP = oauth.Config{
		Origin: get("MCP_PUBLIC_ORIGIN", ""), ClientID: get("MCP_CLIENT_ID", ""),
		ClientName: get("MCP_CLIENT_NAME", ""), RedirectURI: get("MCP_REDIRECT_URI", ""),
	}
	if c.MCP != (oauth.Config{}) {
		if err := c.MCP.Validate(); err != nil {
			return Config{}, err
		}
	}
	if c.NotebookPDFSocket != "" && !filepath.IsAbs(c.NotebookPDFSocket) {
		return Config{}, errors.New("NOTEBOOK_PDF_SOCKET must be an absolute path")
	}
	if c.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))) != nil {
		return Config{}, errors.New("invalid LOG_LEVEL")
	}
	for _, setting := range []struct{ name, value string }{
		{"HTTP_ADDR", c.HTTPAddr}, {"GRPC_ADDR", c.GRPCAddr}, {"ADMIN_ADDR", c.AdminAddr},
		{"IDENTITY_GRPC_ADDR", c.IdentityAddr}, {"ENVIRONMENTS_GRPC_ADDR", c.EnvironmentsAddr},
	} {
		host, port, err := net.SplitHostPort(setting.value)
		number, portErr := strconv.Atoi(port)
		if err != nil || portErr != nil || number < 0 || number > 65535 ||
			((setting.name == "IDENTITY_GRPC_ADDR" || setting.name == "ENVIRONMENTS_GRPC_ADDR") && (host == "" || number == 0)) {
			return Config{}, errors.New("invalid " + setting.name)
		}
	}
	for _, setting := range []struct{ name, value string }{
		{"ACCESS_TOKEN_PUBLIC_KEY_FILE", c.AccessPublicKeyFile}, {"BFF_API_KEY", c.BFFKey}, {"TLS_CERT_FILE", c.TLS.CertFile}, {"TLS_KEY_FILE", c.TLS.KeyFile}, {"TLS_CA_FILE", c.TLS.CAFile},
	} {
		if strings.TrimSpace(setting.value) == "" {
			return Config{}, errors.New("missing " + setting.name)
		}
	}
	if len(strings.TrimSpace(c.CursorKey)) < 32 {
		return Config{}, errors.New("WORKSPACE_CURSOR_KEY must contain at least 32 bytes")
	}
	db, err := url.Parse(c.DatabaseURL)
	if err != nil || (db.Scheme != "postgres" && db.Scheme != "postgresql") || db.Host == "" {
		return Config{}, errors.New("invalid DATABASE_URL")
	}
	c.WorkersPaused, err = strconv.ParseBool(get("WORKERS_PAUSED", "false"))
	if err != nil {
		return Config{}, errors.New("invalid WORKERS_PAUSED")
	}
	c.Billing.Shop = get("YOOKASSA_SHOP_ID", "")
	c.YooKassaKey = get("YOOKASSA_SECRET_KEY", "")
	c.Billing.ReturnURL = get("YOOKASSA_RETURN_URL", "")
	c.YooKassaWebhookAddr = get("YOOKASSA_WEBHOOK_ADDR", "")
	c.Billing.Test, err = strconv.ParseBool(get("YOOKASSA_TEST", "true"))
	if err != nil {
		return Config{}, errors.New("invalid YOOKASSA_TEST")
	}
	c.Billing.Recurring, err = strconv.ParseBool(get("YOOKASSA_RECURRING", "false"))
	if err != nil {
		return Config{}, errors.New("invalid YOOKASSA_RECURRING")
	}
	if c.Billing.Shop != "" || c.YooKassaKey != "" || c.Billing.ReturnURL != "" || c.Billing.Recurring || c.YooKassaWebhookAddr != "" {
		if strings.TrimSpace(c.Billing.Shop) == "" || strings.TrimSpace(c.YooKassaKey) == "" || !yookassa.HTTPSURL(c.Billing.ReturnURL) {
			return Config{}, errors.New("YOOKASSA_SHOP_ID, YOOKASSA_SECRET_KEY and HTTPS YOOKASSA_RETURN_URL are required together")
		}
	}
	if c.YooKassaWebhookAddr != "" {
		host, port, splitErr := net.SplitHostPort(c.YooKassaWebhookAddr)
		number, portErr := strconv.Atoi(port)
		if splitErr != nil || portErr != nil || number < 1 || number > 65535 || !net.ParseIP(host).IsLoopback() {
			return Config{}, errors.New("YOOKASSA_WEBHOOK_ADDR must be a loopback address with port")
		}
	}
	for _, setting := range []struct {
		name, fallback string
		target         *time.Duration
	}{
		{"HTTP_TIMEOUT", "30s", &c.HTTPTimeout}, {"SHUTDOWN_TIMEOUT", "30s", &c.ShutdownTimeout},
	} {
		value, err := time.ParseDuration(get(setting.name, setting.fallback))
		if err != nil || value < time.Second {
			return Config{}, errors.New("invalid " + setting.name)
		}
		*setting.target = value
	}
	return c, nil
}
