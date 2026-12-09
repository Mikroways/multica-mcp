// Command multica-mcp runs the remote MCP server for Multica.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/Mikroways/multica-mcp/internal/config"
	"github.com/Mikroways/multica-mcp/internal/httpserver"
	"github.com/Mikroways/multica-mcp/internal/logging"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/tools"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "multica-mcp:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log := logging.New(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// The key set reads the JWKS of the realm when it sees a new key ID or
	// when the cache is older than 10 minutes, at most once every 30 seconds.
	keys := oauth.NewRemoteKeySet(cfg.JWKSURL, &http.Client{Timeout: 10 * time.Second}, 30*time.Second, 10*time.Minute)
	keys.Start(ctx)
	verifier, err := oauth.NewVerifier(cfg.OAuth(httpserver.ClockSkew), keys)
	if err != nil {
		return err
	}

	reg := prometheus.NewRegistry()
	metrics := httpserver.NewMetrics(reg)
	public := httpserver.NewPublic(httpserver.Config{
		ResourceURL:    cfg.ResourceURL,
		Issuer:         cfg.Issuer,
		Scopes:         cfg.Scopes,
		SessionTimeout: cfg.SessionTimeout,
	}, verifier.Verify, tools.NewServer(version), log, metrics)

	errorLog := slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	servers := []*http.Server{
		{Addr: cfg.ListenAddr, Handler: public, ErrorLog: errorLog,
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second},
		{Addr: cfg.InternalListenAddr, Handler: httpserver.NewInternal(reg), ErrorLog: errorLog,
			ReadHeaderTimeout: 10 * time.Second},
	}

	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func() {
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	log.Info("server started", slog.String("version", version),
		slog.String("listen", cfg.ListenAddr), slog.String("internal_listen", cfg.InternalListenAddr))

	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	log.Info("server stopped")
	return err
}
