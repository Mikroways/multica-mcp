// Package config reads the server configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/Mikroways/multica-mcp/internal/oauth"
)

// DefaultIssuer is the Keycloak realm of Mikroways.
const DefaultIssuer = "https://idp.mikroways.net/auth/realms/mikroways"

// Config is the server configuration.
type Config struct {
	ResourceURL        string // MCP_RESOURCE_URL (required): public URL of /mcp
	Issuer             string // OIDC_ISSUER
	JWKSURL            string // OIDC_JWKS_URL; default: <issuer>/protocol/openid-connect/certs
	Audience           string // OIDC_AUDIENCE
	AllowedAZP         []string
	AllowedAlgs        []string
	Scopes             []string // scopes_supported of the protected resource metadata
	ListenAddr         string   // LISTEN_ADDR: public listener
	InternalListenAddr string   // INTERNAL_LISTEN_ADDR: health and metrics
	LogLevel           slog.Level
	SessionTimeout     time.Duration
}

// OAuth returns the token verifier configuration.
func (c Config) OAuth(clockSkew time.Duration) oauth.Config {
	return oauth.Config{
		Issuer:      c.Issuer,
		Audience:    c.Audience,
		AllowedAZP:  c.AllowedAZP,
		AllowedAlgs: c.AllowedAlgs,
		ClockSkew:   clockSkew,
	}
}

func list(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Load reads the configuration with getenv (normally os.Getenv) and checks it.
func Load(getenv func(string) string) (Config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		ResourceURL:        get("MCP_RESOURCE_URL", ""),
		Issuer:             strings.TrimSuffix(get("OIDC_ISSUER", DefaultIssuer), "/"),
		Audience:           get("OIDC_AUDIENCE", "multica-mcp"),
		AllowedAZP:         list(get("OIDC_ALLOWED_AZP", "multica-mcp-claude")),
		AllowedAlgs:        list(get("OIDC_ALLOWED_ALGS", "RS256")),
		Scopes:             list(get("MCP_SCOPES_SUPPORTED", "openid,email,multica-mcp")),
		ListenAddr:         get("LISTEN_ADDR", ":8080"),
		InternalListenAddr: get("INTERNAL_LISTEN_ADDR", ":9090"),
	}
	c.JWKSURL = get("OIDC_JWKS_URL", c.Issuer+"/protocol/openid-connect/certs")
	insecure := get("MCP_ALLOW_INSECURE", "false") == "true"

	if err := c.LogLevel.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	timeout, err := time.ParseDuration(get("MCP_SESSION_TIMEOUT", "30m"))
	if err != nil {
		return Config{}, fmt.Errorf("MCP_SESSION_TIMEOUT: %w", err)
	}
	c.SessionTimeout = timeout

	if c.ResourceURL == "" {
		return Config{}, errors.New("MCP_RESOURCE_URL is required")
	}
	u, err := url.Parse(c.ResourceURL)
	if err != nil || u.Host == "" {
		return Config{}, errors.New("MCP_RESOURCE_URL is not a valid URL")
	}
	if u.Path != "/mcp" || u.RawQuery != "" || u.Fragment != "" {
		return Config{}, errors.New("MCP_RESOURCE_URL must end in /mcp, without query")
	}
	for name, raw := range map[string]string{
		"MCP_RESOURCE_URL": c.ResourceURL, "OIDC_ISSUER": c.Issuer, "OIDC_JWKS_URL": c.JWKSURL,
	} {
		if !strings.HasPrefix(raw, "https://") && !insecure {
			return Config{}, fmt.Errorf("%s must use https (MCP_ALLOW_INSECURE=true is only for local tests)", name)
		}
	}
	if err := c.OAuth(0).Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}
