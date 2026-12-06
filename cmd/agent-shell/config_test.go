package main

import (
	"os"
	"testing"
)

func TestConnectionsFromComposeEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, key := range []string{"LLM_GATEWAY_URL", "LLM_GATEWAY_KEY", "AGENT_MEMORY_DATABASE_URL", "MEMORY_PASSWORD", "POSTGRES_PASSWORD", "LITELLM_MASTER_KEY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	if err := os.WriteFile(".env", []byte("POSTGRES_PASSWORD='p@:/#%$!'\nLITELLM_MASTER_KEY=local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := loadConnections()
	if err != nil {
		t.Fatal(err)
	}
	if c.gatewayKey != "local" || c.gatewayURL != localGateway {
		t.Fatal("incorrect Compose defaults")
	}
	t.Setenv("LLM_GATEWAY_URL", "https://example.invalid/v1")
	if _, err := loadConnections(); err == nil {
		t.Fatal("used local master key for remote gateway")
	}
	t.Setenv("LLM_GATEWAY_KEY", "custom")
	c, err = loadConnections()
	if err != nil || c.gatewayKey != "custom" {
		t.Fatal("explicit overrides ignored")
	}
}
