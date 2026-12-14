package config_test

import (
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mikroways/multica-mcp/internal/config"
)

// base are the values that every test needs, unless the test sets the key.
var base = map[string]string{
	"OIDC_ISSUER":     "https://idp.example.com/realms/acme",
	"MULTICA_API_URL": "https://api-multica.example.com",
	"PGSSLMODE":       "verify-full",
}

func env(m map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return base[k]
	}
}

func TestStageTwoDefaults(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.MulticaURL != "https://api-multica.example.com" || c.KeysDir != "/etc/multica-mcp/keys" ||
		c.StoreDriver != "postgres" || c.SQLitePath != "" {
		t.Fatalf("config = %+v", c)
	}
}

func TestMulticaURLRequired(t *testing.T) {
	for name, v := range map[string]string{"empty": "", "http": "http://api.example", "no host": "https://"} {
		if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "MULTICA_API_URL": v})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The issuer has no default: a default would trust the realm of one
// organization in every deployment.
func TestIssuerRequired(t *testing.T) {
	for name, v := range map[string]string{"empty": "", "spaces": "  ", "http": "http://idp.example.com/realms/acme", "no host": "https://"} {
		if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "OIDC_ISSUER": v})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// PGSSLMODE accepts only the modes that always encrypt: verify-full
// (default, the server certificate is verified) and require (encrypted, the
// server is not verified). The other modes do not encrypt, or do not make
// sure that the connection is encrypted.
func TestPostgresSSLMode(t *testing.T) {
	for _, mode := range []string{"verify-full", "require"} {
		c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": mode}))
		if err != nil {
			t.Fatalf("PGSSLMODE=%q: %v", mode, err)
		}
		if c.PGSSLMode != mode {
			t.Errorf("PGSSLMode = %q, want %q", c.PGSSLMode, mode)
		}
	}
	for _, mode := range []string{"", "disable", "allow", "prefer", "verify-ca", "REQUIRE"} {
		if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": mode})); err == nil {
			t.Errorf("PGSSLMODE=%q accepted", mode)
		}
	}
	if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "http://localhost/mcp", "MCP_ALLOW_INSECURE": "true",
		"OIDC_ISSUER": "http://localhost:8081/realms/dev", "MULTICA_API_URL": "http://localhost:8082", "PGSSLMODE": "disable"})); err != nil {
		t.Fatalf("insecure local: %v", err)
	}
}

// PGCHANNELBINDING accepts require and disable. Empty keeps the default of
// pgx (prefer): the chart sets it only with sslmode require.
func TestPostgresChannelBinding(t *testing.T) {
	for _, v := range []string{"", "require", "disable"} {
		c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require",
			"PGCHANNELBINDING": v}))
		if err != nil {
			t.Fatalf("PGCHANNELBINDING=%q: %v", v, err)
		}
		if c.PGChannelBinding != v {
			t.Errorf("PGChannelBinding = %q, want %q", c.PGChannelBinding, v)
		}
	}
	for _, v := range []string{"prefer", "REQUIRE", "on"} {
		if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require",
			"PGCHANNELBINDING": v})); err == nil {
			t.Errorf("PGCHANNELBINDING=%q accepted", v)
		}
	}
}

// AllowInsecure is MCP_ALLOW_INSECURE=true.
func TestAllowInsecure(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "http://localhost/mcp", "MCP_ALLOW_INSECURE": "true",
		"OIDC_ISSUER": "http://localhost:8081/realms/dev", "MULTICA_API_URL": "http://localhost:8082", "PGSSLMODE": "disable"}))
	if err != nil || !c.AllowInsecure {
		t.Fatalf("insecure: %v, AllowInsecure = %v", err, c.AllowInsecure)
	}
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp"}))
	if err != nil || c.AllowInsecure {
		t.Fatalf("default: %v, AllowInsecure = %v", err, c.AllowInsecure)
	}
}

// With require, the server says at start that it does not verify Postgres.
func TestWarnings(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require"}))
	if err != nil {
		t.Fatal(err)
	}
	w := c.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "PGSSLMODE=require") || !strings.Contains(w[0], "not verified") {
		t.Fatalf("require: warnings = %q", w)
	}
	// With a CA bundle, pgx verifies the CA with require, but not the host name.
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require",
		"PGSSLROOTCERT": "/etc/ca.pem"}))
	if err != nil {
		t.Fatal(err)
	}
	w = c.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "PGSSLMODE=require") || !strings.Contains(w[0], "host name is not verified") {
		t.Fatalf("require with PGSSLROOTCERT: warnings = %q", w)
	}
	// Channel binding ties SCRAM to the TLS certificate: no warning.
	for _, root := range []string{"", "/etc/ca.pem"} {
		c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require",
			"PGCHANNELBINDING": "require", "PGSSLROOTCERT": root}))
		if err != nil {
			t.Fatal(err)
		}
		if w := c.Warnings(); len(w) != 0 {
			t.Fatalf("require with channel binding (PGSSLROOTCERT=%q): warnings = %q", root, w)
		}
	}
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "require",
		"PGCHANNELBINDING": "disable"}))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "not verified") {
		t.Fatalf("require with channel binding disable: warnings = %q", w)
	}
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "PGSSLMODE": "verify-full"}))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 0 {
		t.Fatalf("verify-full: warnings = %q", w)
	}
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "STORE_DRIVER": "sqlite",
		"SQLITE_PATH": "/data/links.db", "PGSSLMODE": "require"}))
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 0 {
		t.Fatalf("sqlite: warnings = %q", w)
	}
}

func TestSQLiteNeedsPath(t *testing.T) {
	m := map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "STORE_DRIVER": "sqlite", "PGSSLMODE": ""}
	if _, err := config.Load(env(m)); err == nil {
		t.Fatal("sqlite without SQLITE_PATH accepted")
	}
	m["SQLITE_PATH"] = "/data/links.db"
	c, err := config.Load(env(m))
	if err != nil || c.StoreDriver != "sqlite" || c.SQLitePath != "/data/links.db" {
		t.Fatalf("%v %+v", err, c)
	}
	m["STORE_DRIVER"] = "mysql"
	if _, err := config.Load(env(m)); err == nil {
		t.Fatal("unknown driver accepted")
	}
}

func TestDefaults(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://multica-mcp.example.com/mcp"}))
	if err != nil {
		t.Fatal(err)
	}
	const iss = "https://idp.example.com/realms/acme"
	if c.ResourceURL != "https://multica-mcp.example.com/mcp" ||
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

func TestConfirmationFallback(t *testing.T) {
	c, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp"}))
	if err != nil || c.ConfirmationFallback != "off" {
		t.Fatalf("default: %q, %v", c.ConfirmationFallback, err)
	}
	c, err = config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "MCP_CONFIRMATION_FALLBACK": "signed"}))
	if err != nil || c.ConfirmationFallback != "signed" {
		t.Fatalf("signed: %q, %v", c.ConfirmationFallback, err)
	}
	if _, err := config.Load(env(map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "MCP_CONFIRMATION_FALLBACK": "on"})); err == nil {
		t.Fatal("an unknown value was accepted")
	}
}
