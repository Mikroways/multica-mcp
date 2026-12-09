package logging

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestRedactsTokenShapedValues(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelDebug)

	log.Info("event",
		slog.String("x", "eyJhbGciOi.abc.def"),
		slog.String("y", "mul_abcdef"),
		slog.String("z", "Bearer abc"),
		slog.Any("err", errors.New("decode eyJzdWIiOi failed")),
		slog.Group("g", slog.String("w", "token=mat_123")),
		slog.String("ok", "estado_cuenta"),
	)

	out := buf.String()
	for _, bad := range []string{"eyJ", "mul_", "mat_", "Bearer abc"} {
		if strings.Contains(out, bad) {
			t.Fatalf("log contains %q: %s", bad, out)
		}
	}
	if strings.Count(out, "[REDACTED]") != 5 {
		t.Fatalf("expected 5 redactions: %s", out)
	}
	if !strings.Contains(out, "estado_cuenta") {
		t.Fatalf("safe value was redacted: %s", out)
	}
}

func TestRedactsMessage(t *testing.T) {
	var buf bytes.Buffer
	New(&buf, slog.LevelInfo).Info("got eyJabc")
	if strings.Contains(buf.String(), "eyJ") {
		t.Fatalf("message not redacted: %s", buf.String())
	}
}

func TestRedact(t *testing.T) {
	cases := map[string]string{
		"hola":          "hola",
		"BEARER x":      "[REDACTED]",
		"a eyJ b":       "[REDACTED]",
		"/mcp":          "/mcp",
		"MUL_x":         "[REDACTED]",
		"invalid token": "invalid token",
	}
	for in, want := range cases {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}
