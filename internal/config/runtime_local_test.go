package config_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/config"
)

// TestLocalDockerRuntimeRequiresIsolatedConfiguration проверяет обязательные границы локального Docker.
func TestLocalDockerRuntimeRequiresIsolatedConfiguration(t *testing.T) {
	values := map[string]string{
		"RUNTIME_PROVIDER":             "local-docker",
		"RUNTIME_SECRETS_KEY":          base64.StdEncoding.EncodeToString(make([]byte, 32)),
		"RUNTIME_LOCAL_DOCKER_NETWORK": "dev-runtime",
		"RUNTIME_LOCAL_AGENT_IMAGE":    "cellestial-runtime-agent:local",
		"RUNTIME_ENV_NAME":             "dev",
		"RUNTIME_TLS_CA_CERT_FILE":     "/pki/ca.crt",
		"RUNTIME_TLS_CA_KEY_FILE":      "/pki/ca.key",
	}
	load := func() (config.RuntimeConfig, error) {
		return config.LoadRuntimeFrom(func(key string) (string, bool) { v, ok := values[key]; return v, ok })
	}
	got, err := load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Provider != "local-docker" || got.WarmPoolSize != 0 {
		t.Fatalf("unexpected local provider or pool size: %s %d", got.Provider, got.WarmPoolSize)
	}
	for key, bad := range map[string]string{
		"RUNTIME_LOCAL_DOCKER_NETWORK": "bridge",
		"RUNTIME_LOCAL_AGENT_IMAGE":    "",
		"RUNTIME_TLS_CA_KEY_FILE":      "",
		"RUNTIME_ENV_NAME":             "",
		"RUNTIME_WARM_POOL_SIZE":       "1",
	} {
		saved := values[key]
		values[key] = bad
		_, err := load()
		values[key] = saved
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%q: got %v", key, bad, err)
		}
	}
}
