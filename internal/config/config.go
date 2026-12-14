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

// Config is the server configuration.
type Config struct {
	ResourceURL        string // MCP_RESOURCE_URL (required): public URL of /mcp
	Issuer             string // OIDC_ISSUER (required): issuer of the authorization server
	JWKSURL            string // OIDC_JWKS_URL; default: <issuer>/protocol/openid-connect/certs
	Audience           string // OIDC_AUDIENCE
	AllowedAZP         []string
	AllowedAlgs        []string
	Scopes             []string // scopes_supported of the protected resource metadata
	ListenAddr         string   // LISTEN_ADDR: public listener
	InternalListenAddr string   // INTERNAL_LISTEN_ADDR: health and metrics
	LogLevel           slog.Level
	SessionTimeout     time.Duration

	MulticaURL  string // MULTICA_API_URL (required): base URL of the Multica API
	KeysDir     string // MCP_KEYS_DIR: directory with the key files (see keyring.LoadDir)
	StoreDriver string // STORE_DRIVER: "postgres" (PG* variables of libpq) or "sqlite"
	SQLitePath  string // SQLITE_PATH: file of the SQLite store
	// PGSSLMode is PGSSLMODE with STORE_DRIVER=postgres: "verify-full" or
	// "require" (MCP_ALLOW_INSECURE=true allows other modes for local tests).
	PGSSLMode string
	// PGSSLRootCert is PGSSLROOTCERT: the CA bundle of the Postgres server.
	PGSSLRootCert string
	// PGChannelBinding is PGCHANNELBINDING: "require", "disable" or empty
	// (default of pgx). With require, SCRAM authentication is tied to the TLS
	// certificate that the server sent.
	PGChannelBinding string
	// AllowInsecure is MCP_ALLOW_INSECURE=true: only for local tests.
	AllowInsecure bool

	// ConfirmationFallback is MCP_CONFIRMATION_FALLBACK: "off" (default,
	// actions that start agents do not run without elicitation) or "signed".
	ConfirmationFallback string
}

// Modes of PGSSLMODE that the server accepts.
const (
	SSLModeVerifyFull = "verify-full"
	SSLModeRequire    = "require"
)

// ChannelBindingRequire is the value of PGCHANNELBINDING that needs SCRAM
// with channel binding.
const ChannelBindingRequire = "require"

// Warnings returns the messages that the server logs at start, with level warn.
func (c Config) Warnings() []string {
	var w []string
	// With channel binding, SCRAM is tied to the TLS certificate that the
	// server sent: a host on the network path cannot act as the server.
	if c.StoreDriver == "postgres" && c.PGSSLMode == SSLModeRequire && c.PGChannelBinding != ChannelBindingRequire {
		// pgx follows libpq: with a CA bundle, require verifies the
		// certificate chain (as verify-ca), but not the host name.
		if c.PGSSLRootCert == "" {
			w = append(w, "postgres server certificate is not verified (PGSSLMODE=require): "+
				"the connection is encrypted, but a host on the network path can act as the database server")
		} else {
			w = append(w, "postgres server host name is not verified (PGSSLMODE=require with PGSSLROOTCERT): "+
				"the certificate must come from the CA bundle, but it can be the certificate of another server")
		}
	}
	return w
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
		Issuer:             strings.TrimSuffix(get("OIDC_ISSUER", ""), "/"),
		Audience:           get("OIDC_AUDIENCE", "multica-mcp"),
		AllowedAZP:         list(get("OIDC_ALLOWED_AZP", "multica-mcp-claude")),
		AllowedAlgs:        list(get("OIDC_ALLOWED_ALGS", "RS256")),
		Scopes:             list(get("MCP_SCOPES_SUPPORTED", "openid,email,multica-mcp")),
		ListenAddr:         get("LISTEN_ADDR", ":8080"),
		InternalListenAddr: get("INTERNAL_LISTEN_ADDR", ":9090"),
	}
	c.JWKSURL = get("OIDC_JWKS_URL", c.Issuer+"/protocol/openid-connect/certs")
	c.MulticaURL = strings.TrimSuffix(get("MULTICA_API_URL", ""), "/")
	c.KeysDir = get("MCP_KEYS_DIR", "/etc/multica-mcp/keys")
	c.StoreDriver = get("STORE_DRIVER", "postgres")
	c.SQLitePath = get("SQLITE_PATH", "")
	c.ConfirmationFallback = get("MCP_CONFIRMATION_FALLBACK", "off")
	if c.ConfirmationFallback != "off" && c.ConfirmationFallback != "signed" {
		return Config{}, errors.New("MCP_CONFIRMATION_FALLBACK must be off or signed")
	}
	insecure := get("MCP_ALLOW_INSECURE", "false") == "true"
	c.AllowInsecure = insecure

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
	if iu, err := url.Parse(c.Issuer); c.Issuer == "" || err != nil || iu.Host == "" {
		return Config{}, errors.New("OIDC_ISSUER is required and must be a valid URL")
	}
	if mu, err := url.Parse(c.MulticaURL); c.MulticaURL == "" || err != nil || mu.Host == "" {
		return Config{}, errors.New("MULTICA_API_URL is required and must be a valid URL")
	}
	switch c.StoreDriver {
	case "postgres":
		// TLS to Postgres. verify-full verifies the server certificate.
		// require encrypts, but does not verify the server. The other modes
		// do not encrypt, or do not make sure that the connection is encrypted.
		c.PGSSLMode = get("PGSSLMODE", "")
		c.PGSSLRootCert = get("PGSSLROOTCERT", "")
		c.PGChannelBinding = get("PGCHANNELBINDING", "")
		if c.PGSSLMode != SSLModeVerifyFull && c.PGSSLMode != SSLModeRequire && !insecure {
			return Config{}, errors.New("PGSSLMODE must be verify-full or require (MCP_ALLOW_INSECURE=true is only for local tests)")
		}
		if c.PGChannelBinding != "" && c.PGChannelBinding != ChannelBindingRequire && c.PGChannelBinding != "disable" {
			return Config{}, errors.New("PGCHANNELBINDING must be require or disable")
		}
	case "sqlite":
		if c.SQLitePath == "" {
			return Config{}, errors.New("SQLITE_PATH is required with STORE_DRIVER=sqlite")
		}
	default:
		return Config{}, errors.New("STORE_DRIVER must be postgres or sqlite")
	}
	for name, raw := range map[string]string{
		"MCP_RESOURCE_URL": c.ResourceURL, "OIDC_ISSUER": c.Issuer, "OIDC_JWKS_URL": c.JWKSURL,
		"MULTICA_API_URL": c.MulticaURL,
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
