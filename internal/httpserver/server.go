// Package httpserver builds the HTTP handlers of the server.
//
// The public handler serves only /mcp and the protected resource metadata
// (RFC 9728). The internal handler serves /healthz, /readyz and /metrics,
// on a different listener that the Ingress does not publish.
package httpserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/Mikroways/multica-mcp/internal/oauth"
)

// MCPPath is the path of the MCP endpoint.
const MCPPath = "/mcp"

const wellKnownPRM = "/.well-known/oauth-protected-resource"

// ClockSkew is the tolerance for the token expiration.
const ClockSkew = 30 * time.Second

// Config holds the public values of the protected resource.
type Config struct {
	ResourceURL    string   // public URL of /mcp, for example https://multica-mcp.mikroways.net/mcp
	Issuer         string   // Keycloak realm URL
	Scopes         []string // scopes_supported in the metadata
	SessionTimeout time.Duration
}

// ResourceMetadataURL returns the RFC 9728 metadata URL of resourceURL:
// the well-known path goes between the host and the resource path.
func ResourceMetadataURL(resourceURL string) string {
	u, err := url.Parse(resourceURL)
	if err != nil {
		return ""
	}
	path := u.Path
	if path == "/" {
		path = ""
	}
	return u.Scheme + "://" + u.Host + wellKnownPRM + path
}

// NewPublic returns the public handler.
//
// Chain of /mcp: recover → access log → bearer token (401) → identity →
// email_verified (403) → MCP Streamable HTTP. The MCP SDK binds each
// session to TokenInfo.UserID, so a session of another user gets 403.
func NewPublic(cfg Config, verify auth.TokenVerifier, mcpServer *mcp.Server, log *slog.Logger, m *Metrics) http.Handler {
	instrumentTools(mcpServer, toolNames(mcpServer), log, m)

	streamable := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mcpServer },
		&mcp.StreamableHTTPOptions{SessionTimeout: cfg.SessionTimeout}, // Logger nil: the SDK does not log.
	)
	onReject := func(r *http.Request, reason string) {
		m.AuthRejections.WithLabelValues(reason).Inc()
		if ri := infoFrom(r.Context()); ri != nil {
			ri.reason = reason
		}
	}
	mcpHandler := auth.RequireBearerToken(countingVerifier(verify, m), &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: ResourceMetadataURL(cfg.ResourceURL),
		ClockSkew:           ClockSkew,
	})(recordSubject(oauth.RequireAuthorized(onReject)(streamable)))

	prm := auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               cfg.ResourceURL,
		AuthorizationServers:   []string{cfg.Issuer},
		ScopesSupported:        cfg.Scopes,
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "Multica",
	})

	mux := http.NewServeMux()
	mux.Handle(MCPPath, mcpHandler)
	mux.Handle(wellKnownPRM, prm)
	mux.Handle(wellKnownPRM+MCPPath, prm)
	return recoverer(log)(accessLog(log, mux)(mux))
}

// toolNames returns the names of the tools registered in s.
func toolNames(s *mcp.Server) []string {
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		return nil
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "self", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		return nil
	}
	defer cs.Close()
	var names []string
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return names
		}
		names = append(names, tool.Name)
	}
	return names
}
