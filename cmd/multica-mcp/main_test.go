package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/Mikroways/multica-mcp/internal/config"
	"github.com/Mikroways/multica-mcp/internal/logging"
)

type readyFlag bool

func (r readyFlag) Ready() bool { return bool(r) }

func TestReadinessNeedsJWKSAndStore(t *testing.T) {
	ok := func(context.Context) error { return nil }
	down := func(context.Context) error { return errors.New("down") }
	if err := readiness(readyFlag(true), ok)(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if err := readiness(readyFlag(false), ok)(context.Background()); err == nil {
		t.Fatal("ready without the JWKS")
	}
	if err := readiness(readyFlag(true), down)(context.Background()); err == nil {
		t.Fatal("ready without the store")
	}
}

func TestUnknownCommand(t *testing.T) {
	if err := run([]string{"borrar-todo"}); err == nil {
		t.Fatal("unknown command accepted")
	}
}

// Each warning of the configuration is one warn line in the log at start.
func TestLogWarnings(t *testing.T) {
	cfg, err := config.Load(func(k string) string {
		return map[string]string{"MCP_RESOURCE_URL": "https://x.example/mcp", "OIDC_ISSUER": "https://idp.example.com/realms/acme",
			"MULTICA_API_URL": "https://api-multica.example.com", "PGSSLMODE": "require"}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	logWarnings(logging.New(&buf, slog.LevelInfo), cfg)
	var line struct {
		Level string `json:"level"`
		Msg   string `json:"msg"`
	}
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log %q: %v", buf.String(), err)
	}
	if line.Level != "WARN" || line.Msg != cfg.Warnings()[0] {
		t.Fatalf("log = %+v", line)
	}
}
