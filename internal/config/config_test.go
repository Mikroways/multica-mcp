package config_test

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/config"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://multica-mcp.mikroways.net/mcp"}))
	if err != nil {
		t.Fatal(err)
	}
	const iss = "https://idp.mikroways.net/auth/realms/mikroways"
	if c.ResourceURL != "https://multica-mcp.mikroways.net/mcp" ||
		c.Issuer != iss ||
		c.JWKSURL != iss+"/protocol/openid-connect/certs" ||
		c.Audience != "multica-mcp" ||
		!slices.Equal(c.AllowedAZP, []string{"multica-mcp-claude"}) ||
		!slices.Equal(c.AllowedAlgs, []string{"RS256"}) ||
		!slices.Equal(c.Scopes, []string{"openid", "email", "multica-mcp"}) ||
		c.ListenAddr != ":8080" || c.InternalListenAddr != ":9090" ||
		c.LogLevel != slog.LevelInfo || c.SessionTimeout != 30*time.Minute {
		t.Fatalf("config = %+v", c)
	}
}

func TestOverrides(t *testing.T) {
	c, err := config.Load(env(map[string]string{
		"MCP_RESOURCE_URL":    "https://x.example/mcp",
		"OIDC_ISSUER":         "https://kc.example/realms/r",
		"OIDC_ALLOWED_AZP":    "a, b",
		"OIDC_ALLOWED_ALGS":   "RS256,ES256",
		"LOG_LEVEL":           "debug",
		"MCP_SESSION_TIMEOUT": "5m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.JWKSURL != "https://kc.example/realms/r/protocol/openid-connect/certs" ||
		!slices.Equal(c.AllowedAZP, []string{"a", "b"}) ||
		!slices.Equal(c.AllowedAlgs, []string{"RS256", "ES256"}) ||
		c.LogLevel != slog.LevelDebug || c.SessionTimeout != 5*time.Minute {
		t.Fatalf("config = %+v", c)
	}
}

func TestInvalid(t *testing.T) {
	cases := map[string]map[string]string{
		"no resource url":   {},
		"http resource url": {"MCP_RESOURCE_URL": "http://x.example/mcp"},
		"path not /mcp":     {"MCP_RESOURCE_URL": "https://x.example/other"},
		"hmac alg":          {"MCP_RESOURCE_URL": "https://x.example/mcp", "OIDC_ALLOWED_ALGS": "HS256"},
		"azp equals aud":    {"MCP_RESOURCE_URL": "https://x.example/mcp", "OIDC_ALLOWED_AZP": "multica-mcp"},
		"http issuer":       {"MCP_RESOURCE_URL": "https://x.example/mcp", "OIDC_ISSUER": "http://kc.example/realms/r"},
		"bad log level":     {"MCP_RESOURCE_URL": "https://x.example/mcp", "LOG_LEVEL": "verbose"},
		"bad timeout":       {"MCP_RESOURCE_URL": "https://x.example/mcp", "MCP_SESSION_TIMEOUT": "soon"},
	}
	for name, m := range cases {
		if _, err := config.Load(env(m)); err == nil {
			t.Errorf("%s: Load accepted invalid config", name)
		}
	}
}

func TestInsecureAllowedForLocalTests(t *testing.T) {
	_, err := config.Load(env(map[string]string{
		"MCP_RESOURCE_URL": "http://localhost:8080/mcp", "MCP_ALLOW_INSECURE": "true",
		"OIDC_ISSUER": "http://localhost:8081/realms/dev",
	}))
	if err != nil {
		t.Fatal(err)
	}
}
