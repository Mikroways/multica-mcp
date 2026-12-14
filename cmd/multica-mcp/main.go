// Command multica-mcp runs the remote MCP server for Multica.
//
// Usage:
//
//	multica-mcp           run the server
//	multica-mcp rekey     encrypt again every link with the active key
//	multica-mcp cleanup   remove invalid or unused links and revoke their PATs
//	multica-mcp -version  print the version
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
	"github.com/Mikroways/multica-mcp/internal/keyring"
	"github.com/Mikroways/multica-mcp/internal/linking"
	"github.com/Mikroways/multica-mcp/internal/logging"
	"github.com/Mikroways/multica-mcp/internal/multica"
	"github.com/Mikroways/multica-mcp/internal/oauth"
	"github.com/Mikroways/multica-mcp/internal/store"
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
	if err := run(flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "multica-mcp:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd != "serve" && cmd != "rekey" && cmd != "cleanup" {
		return fmt.Errorf("unknown command %q (use rekey, cleanup or no command)", cmd)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	log := logging.New(os.Stdout, cfg.LogLevel)
	logWarnings(log, cfg)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, links, confirmationMAC, err := openLinking(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer st.Close()

	switch cmd {
	case "rekey":
		n, err := links.Rekey(ctx)
		log.Info("rekey finished", slog.Int("updated", n), slog.Bool("ok", err == nil))
		return err
	case "cleanup":
		n, err := links.Cleanup(ctx)
		log.Info("cleanup finished", slog.Int("removed", n), slog.Bool("ok", err == nil))
		return err
	}
	return serve(ctx, cfg, log, st, links, confirmationMAC)
}

// logWarnings logs each warning of the configuration, with level warn.
func logWarnings(log *slog.Logger, cfg config.Config) {
	for _, w := range cfg.Warnings() {
		log.Warn(w)
	}
}

// openLinking reads the keys, opens the store and builds the linking service.
// It also returns the key of the `confirmacion` values.
func openLinking(ctx context.Context, cfg config.Config, log *slog.Logger) (*store.Store, *linking.Service, *keyring.MAC, error) {
	kr, emailMAC, confirmationMAC, err := keyring.LoadDir(cfg.KeysDir)
	if err != nil {
		return nil, nil, nil, err
	}
	dsn := "" // postgres: PG* variables of libpq
	if cfg.StoreDriver == store.DriverSQLite {
		dsn = cfg.SQLitePath
	}
	st, err := store.Open(ctx, cfg.StoreDriver, dsn, store.Options{
		AllowInsecure:         cfg.AllowInsecure,
		RequireChannelBinding: cfg.PGChannelBinding == config.ChannelBindingRequire,
		SSLMode:               cfg.PGSSLMode,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	mc := multica.New(cfg.MulticaURL, &http.Client{Timeout: 15 * time.Second}, version)
	return st, linking.New(st, kr, emailMAC, mc, log, linking.DefaultConfig()), confirmationMAC, nil
}

// readiness is ready when the JWKS is loaded and the store answers.
func readiness(keys interface{ Ready() bool }, ping func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if !keys.Ready() {
			return errors.New("JWKS not loaded")
		}
		return ping(ctx)
	}
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger, st *store.Store, links *linking.Service,
	confirmationMAC *keyring.MAC) error {
	// The key set reads the JWKS of the realm when it sees a new key ID or
	// when the cache is older than 10 minutes, at most once every 30 seconds.
	keys := oauth.NewRemoteKeySet(cfg.JWKSURL, &http.Client{Timeout: 10 * time.Second}, 30*time.Second, 10*time.Minute)
	keys.Start(ctx)
	verifier, err := oauth.NewVerifier(cfg.OAuth(httpserver.ClockSkew), keys)
	if err != nil {
		return err
	}

	mcpServer, err := tools.NewServer(version, links, tools.Options{
		Fallback: cfg.ConfirmationFallback, ConfirmationMAC: confirmationMAC, Log: log,
	})
	if err != nil {
		return err
	}
	if cfg.ConfirmationFallback == tools.FallbackSigned {
		log.Warn("signed confirmation enabled: clients without elicitation can start agents")
	}

	reg := prometheus.NewRegistry()
	metrics := httpserver.NewMetrics(reg)
	public := httpserver.NewPublic(httpserver.Config{
		ResourceURL:    cfg.ResourceURL,
		Issuer:         cfg.Issuer,
		Scopes:         cfg.Scopes,
		SessionTimeout: cfg.SessionTimeout,
	}, verifier.Verify, mcpServer, log, metrics)

	errorLog := slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	servers := []*http.Server{
		{Addr: cfg.ListenAddr, Handler: public, ErrorLog: errorLog,
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second},
		{Addr: cfg.InternalListenAddr, Handler: httpserver.NewInternal(reg, readiness(keys, st.Ping)), ErrorLog: errorLog,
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
