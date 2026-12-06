package gateway

import (
	"os"
	"testing"
)

func TestGatewaySettings(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{"LLM_GATEWAY_URL", "LLM_GATEWAY_KEY", "LITELLM_MASTER_KEY"} {
		t.Setenv(name, "")
	}
	if _, err := NewFromEnv(); err == nil {
		t.Fatal("missing key accepted")
	}
	if err := os.WriteFile(".env", []byte("LITELLM_MASTER_KEY='local-test'\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := NewFromEnv()
	if err != nil || c.APIKey != "local-test" || c.BaseURL != localURL {
		t.Fatal("local fallback failed", err)
	}
	t.Setenv("LLM_GATEWAY_URL", "https://example.invalid/v1")
	if _, err := NewFromEnv(); err == nil {
		t.Fatal("implicit local master key accepted for remote URL")
	}
	if err := os.WriteFile(".env", []byte("LLM_GATEWAY_KEY=file-test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = NewFromEnv()
	if err != nil || c.APIKey != "file-test" {
		t.Fatal("file client key failed", err)
	}
	t.Setenv("LLM_GATEWAY_KEY", "environment-test")
	c, err = NewFromEnv()
	if err != nil || c.APIKey != "environment-test" || c.BaseURL != "https://example.invalid/v1" {
		t.Fatal("environment override failed", err)
	}
}
